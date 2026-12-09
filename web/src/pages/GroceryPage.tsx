import { useState, useEffect, useRef, useCallback } from 'react'
import { useTranslation } from 'react-i18next'
import { Plus, Trash2, Check, X, Mic, MicOff } from 'lucide-react'
import { useAuth } from '../auth'
import { useToast } from '../hooks/useToast'
import ToastList from '../components/ToastList'

interface GroceryItem {
  id: number
  household_id: number
  content: string
  original_text: string
  source_language: string
  checked: boolean
  sort_order: number
  added_by: number
  created_at: string
}

interface TranslatedItem {
  item: string
  original: string
  language: string
}

// Mirror the backend ordering (checked ASC, sort_order ASC, created_at ASC) so
// incremental SSE patches keep the same visual order as a full fetch.
function sortItems(items: GroceryItem[]): GroceryItem[] {
  return [...items].sort((a, b) => {
    if (a.checked !== b.checked) return a.checked ? 1 : -1
    if (a.sort_order !== b.sort_order) return a.sort_order - b.sort_order
    return a.created_at.localeCompare(b.created_at)
  })
}

// How long the Undo button stays available after a destructive action.
const UNDO_WINDOW_MS = 8000

// The most recent undoable action. Only one is ever pending: starting a new
// destructive action replaces it, so an older action can no longer be undone.
type PendingUndo =
  | { kind: 'check'; itemId: number }
  | { kind: 'clear'; items: GroceryItem[] }

type SpeechRecognitionType = typeof window extends { SpeechRecognition: infer T } ? T : unknown

function getSpeechRecognitionCtor(): (new () => SpeechRecognitionType) | undefined {
  if (typeof window === 'undefined') return undefined
  const w = window as unknown as Record<string, unknown>
  return (w.SpeechRecognition ?? w.webkitSpeechRecognition) as (new () => SpeechRecognitionType) | undefined
}

export default function GroceryPage() {
  const { t } = useTranslation(['grocery', 'common'])
  const { user } = useAuth()
  const [items, setItems] = useState<GroceryItem[]>([])
  const [newItem, setNewItem] = useState('')
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [adding, setAdding] = useState(false)
  const [isRecording, setIsRecording] = useState(false)
  const [isTranslating, setIsTranslating] = useState(false)
  const inputRef = useRef<HTMLInputElement>(null)
  const recognitionRef = useRef<SpeechRecognitionType | null>(null)
  const { toasts, showToast, dismissToast } = useToast()
  const pendingUndoRef = useRef<PendingUndo | null>(null)
  const pendingToastIdRef = useRef<number | null>(null)

  const fetchItems = useCallback(async (signal?: AbortSignal) => {
    const res = await fetch('/api/grocery/items', { credentials: 'include', signal })
    if (!res.ok) throw new Error('fetch failed')
    const data = await res.json()
    return data.items as GroceryItem[]
  }, [])

  // Initial load
  useEffect(() => {
    if (!user) return
    const controller = new AbortController()
    ;(async () => {
      try {
        const fetched = await fetchItems(controller.signal)
        if (!controller.signal.aborted) setItems(fetched)
      } catch {
        if (!controller.signal.aborted) setError(t('errors.failedToLoad'))
      } finally {
        if (!controller.signal.aborted) setLoading(false)
      }
    })()
    return () => { controller.abort() }
  }, [user, fetchItems, t])

  // Subscribe to the household's SSE stream for instant shared-list updates.
  // Incremental events patch local state so optimistic check/uncheck is never
  // clobbered; a single refetch on (re)connect resyncs anything missed while
  // disconnected. The 5-second polling interval this replaces is gone, so an
  // idle tab issues no recurring /grocery/items requests.
  useEffect(() => {
    if (!user) return

    const source = new EventSource('/api/grocery/events', { withCredentials: true })
    // The initial load effect already populates the list, so skip the refetch
    // on the very first open and only resync on subsequent reconnects.
    let firstOpen = true

    const resync = () => {
      fetchItems()
        .then(fetched => {
          if (source.readyState !== EventSource.CLOSED) setItems(fetched)
        })
        .catch(() => { /* a failed resync is retried on the next reconnect */ })
    }

    source.onopen = () => {
      if (firstOpen) {
        firstOpen = false
        return
      }
      resync()
    }

    const on = (name: string, handler: (data: unknown) => void) =>
      source.addEventListener(name, e => {
        try {
          handler(JSON.parse((e as MessageEvent).data))
        } catch {
          // Malformed payload — ignore; the next reconnect resyncs full state.
        }
      })

    on('item_added', data => {
      const item = data as GroceryItem
      setItems(prev => (prev.some(i => i.id === item.id) ? prev : sortItems([...prev, item])))
    })

    on('item_changed', data => {
      const { id, checked } = data as { id: number; checked: boolean }
      setItems(prev => sortItems(prev.map(i => (i.id === id ? { ...i, checked } : i))))
    })

    on('item_reordered', data => {
      const { id, sort_order } = data as { id: number; sort_order: number }
      setItems(prev => sortItems(prev.map(i => (i.id === id ? { ...i, sort_order } : i))))
    })

    on('item_removed', data => {
      const { ids } = data as { ids: number[] }
      const removed = new Set(ids)
      setItems(prev => prev.filter(i => !removed.has(i.id)))
    })

    return () => { source.close() }
  }, [user, fetchItems])

  // Unmount cleanup: abort any in-flight translation and stop any active recognition
  useEffect(() => {
    return () => {
      translateControllerRef.current?.abort()
      translateControllerRef.current = null
      const recognition = recognitionRef.current as { stop?: () => void } | null
      recognition?.stop?.()
      recognitionRef.current = null
    }
  }, [])

  const handleAdd = async () => {
    const text = newItem.trim()
    if (!text || adding) return
    setAdding(true)
    setError('')
    try {
      const res = await fetch('/api/grocery/items', {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ content: text }),
      })
      if (!res.ok) throw new Error('add failed')
      const data = await res.json()
      // The SSE item_added event for this item may already have landed.
      setItems(prev => (prev.some(i => i.id === data.item.id)
        ? prev
        : [...prev.filter(i => !i.checked), data.item, ...prev.filter(i => i.checked)]))
      setNewItem('')
      inputRef.current?.focus()
    } catch {
      setError(t('errors.failedToAdd'))
    } finally {
      setAdding(false)
    }
  }

  const addTranslatedItems = async (translatedItems: TranslatedItem[]) => {
    const results = await Promise.allSettled(
      translatedItems.map(ti =>
        fetch('/api/grocery/items', {
          method: 'POST',
          credentials: 'include',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            content: ti.item,
            original_text: ti.original,
            source_language: ti.language,
          }),
        }).then(res => {
          if (!res.ok) throw new Error('add failed')
          return res.json()
        })
      )
    )
    const failed = results.some(r => r.status === 'rejected')
    if (failed) setError(t('errors.failedToAdd'))
    // Refetch to get authoritative ordering
    try {
      const fetched = await fetchItems()
      setItems(fetched)
    } catch {
      // If refetch fails, add successful items optimistically
      const added = results
        .filter((r): r is PromiseFulfilledResult<{ item: GroceryItem }> => r.status === 'fulfilled')
        .map(r => r.value.item)
      if (added.length > 0) {
        setItems(prev => {
          const fresh = added.filter(a => !prev.some(i => i.id === a.id))
          return [...prev.filter(i => !i.checked), ...fresh, ...prev.filter(i => i.checked)]
        })
      }
    }
  }

  const translateControllerRef = useRef<AbortController | null>(null)

  const handleVoiceInput = async (transcript: string) => {
    translateControllerRef.current?.abort()
    const controller = new AbortController()
    // eslint-disable-next-line react-hooks/immutability
    translateControllerRef.current = controller
    setIsTranslating(true)
    setError('')
    try {
      const res = await fetch('/api/grocery/translate', {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text: transcript }),
        signal: controller.signal,
      })
      if (!res.ok) throw new Error('translate failed')
      const data = await res.json()
      await addTranslatedItems(data.items as TranslatedItem[])
    } catch (err) {
      if (err instanceof DOMException && err.name === 'AbortError') return
      setError(t('errors.failedToTranslate'))
    } finally {
      if (translateControllerRef.current === controller) {
        setIsTranslating(false)
        translateControllerRef.current = null
      }
    }
  }

  const toggleRecording = () => {
    if (isRecording) {
      const recognition = recognitionRef.current as { stop?: () => void } | null
      recognition?.stop?.()
      setIsRecording(false)
      return
    }

    const Ctor = getSpeechRecognitionCtor()
    if (!Ctor) return

    const recognition = new Ctor() as Record<string, unknown>
    recognition.continuous = false
    recognition.interimResults = false

    recognition.onresult = (event: { results: { transcript: string }[][] }) => {
      const transcript = event.results[0][0].transcript
      setIsRecording(false)
      if (transcript.trim()) {
        handleVoiceInput(transcript.trim())
      }
    }

    recognition.onerror = (event: { error?: string; message?: string; type?: string }) => {
      const speechError = event.error || event.message || event.type
      setError(speechError ? `${t('errors.failedToTranslate')}: ${speechError}` : t('errors.failedToTranslate'))
      setIsRecording(false)
    }

    recognition.onend = () => {
      setIsRecording(false)
    }

    recognitionRef.current = recognition as SpeechRecognitionType
    setError('')
    try {
      ;(recognition as { start: () => void }).start()
      setIsRecording(true)
    } catch {
      recognitionRef.current = null
      setIsRecording(false)
      setError(t('errors.failedToStartRecording'))
    }
  }

  // Resync with the server so what's on screen matches what was actually stored.
  const resync = async () => {
    try {
      const fetched = await fetchItems()
      setItems(fetched)
    } catch {
      // If the refetch also fails, leave the current state in place
    }
  }

  // Optimistically flip an item's checked flag, then persist it. Throws if the
  // request fails so callers can decide how to surface the error.
  const applyCheck = async (itemId: number, newChecked: boolean) => {
    setItems(prev => {
      const updated = prev.map(i => i.id === itemId ? { ...i, checked: newChecked } : i)
      return [...updated.filter(i => !i.checked), ...updated.filter(i => i.checked)]
    })
    const res = await fetch(`/api/grocery/items/${itemId}/check`, {
      method: 'PATCH',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ checked: newChecked }),
    })
    if (!res.ok) throw new Error('toggle failed')
  }

  const runUndo = async () => {
    const pending = pendingUndoRef.current
    pendingUndoRef.current = null
    pendingToastIdRef.current = null
    if (!pending) return
    try {
      if (pending.kind === 'check') {
        await applyCheck(pending.itemId, false)
      } else {
        // No restore endpoint exists, so re-create each cleared item and check it
        // again. Restored rows get new ids and land at the end of the sort order.
        for (const item of pending.items) {
          const res = await fetch('/api/grocery/items', {
            method: 'POST',
            credentials: 'include',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              content: item.content,
              original_text: item.original_text,
              source_language: item.source_language,
            }),
          })
          if (!res.ok) throw new Error('restore failed')
          const data = await res.json()
          const restored = data.item as GroceryItem
          const checkRes = await fetch(`/api/grocery/items/${restored.id}/check`, {
            method: 'PATCH',
            credentials: 'include',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ checked: true }),
          })
          if (!checkRes.ok) throw new Error('restore failed')
        }
        // Let the server be the single source of truth for the restored rows so
        // they can't duplicate what the SSE stream already delivered.
        const fetched = await fetchItems()
        setItems(fetched)
      }
    } catch {
      showToast(t('errors.failedToUndo'), 'error')
      await resync()
    }
  }

  // Replaces any still-pending undo toast — only the most recent action is undoable.
  const showUndoToast = (message: string) => {
    if (pendingToastIdRef.current !== null) dismissToast(pendingToastIdRef.current)
    pendingToastIdRef.current = showToast(message, 'success', {
      durationMs: UNDO_WINDOW_MS,
      action: { label: t('undo'), onClick: () => { void runUndo() } },
    })
  }

  const handleToggle = async (item: GroceryItem) => {
    const newChecked = !item.checked
    setError('')
    try {
      await applyCheck(item.id, newChecked)
      if (newChecked) {
        pendingUndoRef.current = { kind: 'check', itemId: item.id }
        showUndoToast(t('toast.itemCheckedOff'))
      }
    } catch {
      // Refetch on failure to get authoritative state, avoiding stale-closure overwrites
      await resync()
      setError(t('errors.failedToUpdate'))
    }
  }

  const handleClearCompleted = async () => {
    const cleared = items.filter(i => i.checked)
    if (cleared.length === 0) return
    setError('')
    const snapshot = [...items]
    // Optimistic remove
    setItems(prev => prev.filter(i => !i.checked))
    try {
      const res = await fetch('/api/grocery/completed', {
        method: 'DELETE',
        credentials: 'include',
      })
      if (!res.ok) throw new Error('clear failed')
      pendingUndoRef.current = { kind: 'clear', items: cleared }
      showUndoToast(t('toast.itemsCleared', { count: cleared.length }))
    } catch {
      // Revert to pre-optimistic snapshot to avoid duplicates and ordering issues
      setItems(snapshot)
      setError(t('errors.failedToClear'))
    }
  }

  const unchecked = items.filter(i => !i.checked)
  const checked = items.filter(i => i.checked)
  const speechSupported = !!getSpeechRecognitionCtor()

  if (loading) {
    return (
      <div className="flex items-center justify-center h-64" role="status">
        <div className="animate-spin rounded-full h-8 w-8 border-b-2 border-blue-500" />
      </div>
    )
  }

  return (
    <div className="max-w-lg mx-auto px-4 py-6">
      <h1 className="text-2xl font-bold mb-6">{t('title')}</h1>

      {error && (
        <div role="alert" className="mb-4 p-3 bg-red-900/50 border border-red-700 rounded-lg text-red-200 text-sm flex items-center justify-between">
          <span>{error}</span>
          <button onClick={() => setError('')} className="ml-2 text-red-400 hover:text-red-200 cursor-pointer" aria-label={t('common:actions.close')}>
            <X size={16} />
          </button>
        </div>
      )}

      {isTranslating && (
        <div className="mb-4 p-3 bg-blue-900/50 border border-blue-700 rounded-lg text-blue-200 text-sm flex items-center gap-2">
          <div className="animate-spin rounded-full h-4 w-4 border-b-2 border-blue-400" />
          <span>{t('translating')}</span>
        </div>
      )}

      {/* Add item input */}
      <div className="flex gap-2 mb-6">
        <input
          ref={inputRef}
          type="text"
          value={newItem}
          onChange={e => setNewItem(e.target.value)}
          onKeyDown={e => { if (e.key === 'Enter') handleAdd() }}
          placeholder={t('addPlaceholder')}
          className="flex-1 min-w-0 bg-gray-800 border border-gray-700 rounded-lg px-4 py-3 text-white placeholder-gray-500 focus:outline-none focus:border-blue-500"
          aria-label={t('addPlaceholder')}
        />
        {speechSupported && (
          <button
            onClick={toggleRecording}
            disabled={isTranslating}
            className={`shrink-0 rounded-lg px-3 py-3 flex items-center justify-center cursor-pointer transition-colors ${
              isRecording
                ? 'bg-red-600 hover:bg-red-700 text-white'
                : 'bg-gray-700 hover:bg-gray-600 text-gray-300 hover:text-white'
            } disabled:opacity-50 disabled:cursor-not-allowed`}
            aria-label={isRecording ? t('voice.stop') : t('voice.start')}
          >
            {isRecording ? (
              <span className="relative flex items-center justify-center">
                <span className="absolute inline-flex h-8 w-8 rounded-full bg-red-400 opacity-40 animate-ping" />
                <MicOff size={20} />
              </span>
            ) : (
              <Mic size={20} />
            )}
          </button>
        )}
        <button
          onClick={handleAdd}
          disabled={!newItem.trim() || adding}
          className="shrink-0 bg-blue-600 hover:bg-blue-700 disabled:opacity-50 disabled:cursor-not-allowed text-white rounded-lg px-4 py-3 flex items-center gap-2 cursor-pointer transition-colors"
          aria-label={t('add')}
        >
          <Plus size={20} />
          <span className="hidden sm:inline">{t('add')}</span>
        </button>
      </div>

      {/* Item list */}
      {items.length === 0 ? (
        <div className="text-center py-12 text-gray-500">
          <p className="text-lg">{t('empty')}</p>
          <p className="text-sm mt-1">{t('emptyHint')}</p>
        </div>
      ) : (
        <div className="space-y-1">
          {/* Unchecked items */}
          {unchecked.map(item => (
            <GroceryItemRow key={item.id} item={item} onToggle={handleToggle} />
          ))}

          {/* Checked items section */}
          {checked.length > 0 && (
            <>
              <div className="flex items-center justify-between pt-4 pb-2">
                <span className="text-sm text-gray-500">{t('checkedSection')} ({checked.length})</span>
                <button
                  onClick={handleClearCompleted}
                  className="flex items-center gap-1.5 text-sm text-red-400 hover:text-red-300 cursor-pointer transition-colors"
                >
                  <Trash2 size={14} />
                  {t('clearCompleted')}
                </button>
              </div>
              {checked.map(item => (
                <GroceryItemRow key={item.id} item={item} onToggle={handleToggle} />
              ))}
            </>
          )}
        </div>
      )}

      <ToastList toasts={toasts} onDismiss={dismissToast} />
    </div>
  )
}

function GroceryItemRow({ item, onToggle }: { item: GroceryItem; onToggle: (item: GroceryItem) => void }) {
  const { t } = useTranslation('grocery')
  const showOriginal = item.original_text && item.original_text !== item.content

  return (
    <button
      onClick={() => onToggle(item)}
      role="checkbox"
      aria-checked={item.checked}
      className="flex items-start gap-3 w-full px-3 py-3 rounded-lg hover:bg-gray-800/50 transition-colors cursor-pointer text-left"
    >
      <span
        aria-hidden="true"
        className={`shrink-0 mt-0.5 w-6 h-6 rounded border-2 flex items-center justify-center transition-colors ${
          item.checked
            ? 'bg-green-600 border-green-600'
            : 'border-gray-600 hover:border-gray-400'
        }`}
      >
        {item.checked && <Check size={14} className="text-white" />}
      </span>
      <span className="min-w-0 flex-1">
        <span className={`block text-sm ${item.checked ? 'line-through text-gray-500' : 'text-white'}`}>
          {item.content}
        </span>
        {showOriginal && (
          <span className="block text-xs text-gray-500 mt-0.5">
            {t('item.original', { text: item.original_text })}
          </span>
        )}
      </span>
    </button>
  )
}
