import { useRef, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, Plus, Search } from 'lucide-react'
import { Dialog, DialogBody, DialogFooter, DialogHeader } from '../../components/ui/dialog'
import { api, type Found, type Options, type SearchKind } from './api'
import { errorText } from './format'

const LAST_KEY = 'hytte-media-last-choice'
type Choice = { profile?: number; folder?: string }

/** The profile and folder used last time, per kind: they rarely change. */
function lastChoice(kind: SearchKind): Choice {
  try {
    return (JSON.parse(localStorage.getItem(LAST_KEY) ?? '{}') as Record<string, Choice>)[kind] ?? {}
  } catch {
    return {}
  }
}
function rememberChoice(kind: SearchKind, c: Choice) {
  const all = { series: lastChoice('series'), movie: lastChoice('movie'), [kind]: c }
  localStorage.setItem(LAST_KEY, JSON.stringify(all))
}

const field = 'mt-1 w-full rounded-lg border border-gray-700 bg-gray-800 px-3 py-2 text-white'

function AddDialog({ kind, item, options, onClose, onAdded }: {
  kind: SearchKind; item: Found; options: Options; onClose: () => void; onAdded: () => void
}) {
  const { t } = useTranslation('media')
  const last = lastChoice(kind)
  const [profile, setProfile] = useState(options.profiles.find(p => p.id === last.profile)?.id ?? options.profiles[0]?.id ?? 0)
  const [folder, setFolder] = useState(options.folders.find(f => f === last.folder) ?? options.folders[0] ?? '')
  const [monitor, setMonitor] = useState('all')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const add = async () => {
    setBusy(true)
    setError('')
    try {
      await api.add({ kind, external_id: item.external_id, profile_id: profile, folder, monitor })
      rememberChoice(kind, { profile, folder })
      onAdded()
    } catch (e) {
      setError(errorText(e, t))
      setBusy(false)
    }
  }
  return (
    <Dialog open onClose={onClose} aria-labelledby="media-add-title">
      <DialogHeader id="media-add-title" title={item.year ? `${item.title} (${item.year})` : item.title} onClose={onClose} />
      <DialogBody className="space-y-4 text-sm">
        {item.overview && <p className="line-clamp-4 text-gray-400">{item.overview}</p>}
        {kind === 'series' && (
          <label className="block text-gray-300">{t('add.monitor')}
            <select value={monitor} onChange={e => setMonitor(e.target.value)} className={field}>
              <option value="all">{t('add.all')}</option>
              <option value="future">{t('add.future')}</option>
              <option value="firstSeason">{t('add.firstSeason')}</option>
            </select>
          </label>
        )}
        <label className="block text-gray-300">{t('add.quality')}
          <select value={profile} onChange={e => setProfile(Number(e.target.value))} className={field}>
            {options.profiles.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
        </label>
        {options.folders.length > 1 && (
          <label className="block text-gray-300">{t('add.folder')}
            <select value={folder} onChange={e => setFolder(e.target.value)} className={field}>
              {options.folders.map(f => <option key={f} value={f}>{f}</option>)}
            </select>
          </label>
        )}
        {error && <p role="alert" className="text-red-300">{error}</p>}
      </DialogBody>
      <DialogFooter>
        <button type="button" disabled={busy || !profile || !folder} onClick={() => { void add() }} className="cursor-pointer rounded-lg bg-blue-600 px-4 py-2 text-sm font-medium text-white hover:bg-blue-500 disabled:opacity-50">
          {busy ? t('add.adding') : t('add.button')}
        </button>
      </DialogFooter>
    </Dialog>
  )
}

export default function FindTab() {
  const { t } = useTranslation('media')
  const [kind, setKind] = useState<SearchKind>('series')
  const [term, setTerm] = useState('')
  const [results, setResults] = useState<Found[] | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [adding, setAdding] = useState<{ item: Found; options: Options } | null>(null)
  const request = useRef<AbortController | null>(null)

  const search = async (k: SearchKind) => {
    request.current?.abort()
    const c = new AbortController()
    request.current = c
    setBusy(true)
    setError('')
    setResults(null)
    try {
      const found = await api.search(k, term.trim(), c.signal)
      if (!c.signal.aborted) setResults(found)
    } catch (e) {
      if (!c.signal.aborted) setError(errorText(e, t))
    } finally {
      if (!c.signal.aborted) setBusy(false)
    }
  }
  const pick = (k: SearchKind) => {
    setKind(k)
    if (term.trim()) void search(k)
    else setResults(null)
  }
  const open = async (item: Found) => {
    setError('')
    try {
      setAdding({ item, options: await api.options(kind) })
    } catch (e) {
      setError(errorText(e, t))
    }
  }
  const added = () => {
    const id = adding?.item.external_id
    setResults(rs => rs?.map(r => (r.external_id === id ? { ...r, in_library: true } : r)) ?? null)
    setAdding(null)
  }

  return (
    <div className="space-y-4">
      <div className="flex gap-2">
        {(['series', 'movie'] as const).map(k => (
          <button
            key={k}
            type="button"
            aria-pressed={kind === k}
            onClick={() => pick(k)}
            className={`cursor-pointer rounded-full px-4 py-1.5 text-sm ${kind === k ? 'bg-blue-600 text-white' : 'bg-gray-800 text-gray-300 hover:text-white'}`}
          >
            {k === 'series' ? t('find.series') : t('find.movies')}
          </button>
        ))}
      </div>
      <form className="flex gap-2" onSubmit={(e: FormEvent) => { e.preventDefault(); if (term.trim()) void search(kind) }}>
        <input
          type="search"
          value={term}
          onChange={e => setTerm(e.target.value)}
          aria-label={t('find.label')}
          placeholder={t('find.label')}
          className="min-w-0 flex-1 rounded-lg border border-gray-700 bg-gray-800 px-3 py-2 text-white placeholder:text-gray-500"
        />
        <button type="submit" disabled={!term.trim()} aria-label={t('find.search')} className="cursor-pointer rounded-lg bg-blue-600 px-4 text-white hover:bg-blue-500 disabled:opacity-50">
          <Search size={18} aria-hidden="true" />
        </button>
      </form>
      {error && <p role="alert" className="text-sm text-red-300">{error}</p>}
      {busy && <p role="status" className="text-sm text-gray-400">{t('find.searching')}</p>}
      {results?.length === 0 && <p className="text-sm text-gray-400">{t('find.nothing')}</p>}
      {results && results.length > 0 && (
        <ul className="grid grid-cols-1 gap-3 md:grid-cols-2">
          {results.map(r => (
            <li key={r.external_id} className="flex gap-3 rounded-xl bg-gray-800 p-3">
              {r.poster
                ? <img src={r.poster} alt="" loading="lazy" referrerPolicy="no-referrer" className="h-28 w-19 shrink-0 rounded bg-gray-700 object-cover" />
                : <div className="h-28 w-19 shrink-0 rounded bg-gray-700" />}
              <div className="flex min-w-0 flex-1 flex-col">
                <p className="font-medium text-white">{r.title} {r.year > 0 && <span className="font-normal text-gray-400">{r.year}</span>}</p>
                <p className="line-clamp-2 text-xs text-gray-400">{r.overview}</p>
                <div className="mt-auto pt-2">
                  {r.in_library
                    ? <span className="inline-flex items-center gap-1 text-sm text-green-400"><Check size={15} aria-hidden="true" />{t('find.have')}</span>
                    : (
                      <button type="button" aria-label={t('find.addOne', { title: r.title })} onClick={() => { void open(r) }} className="inline-flex cursor-pointer items-center gap-1 rounded-lg bg-gray-700 px-3 py-1.5 text-sm text-white hover:bg-gray-600">
                        <Plus size={15} aria-hidden="true" />{t('add.button')}
                      </button>
                    )}
                </div>
              </div>
            </li>
          ))}
        </ul>
      )}
      {adding && <AddDialog kind={kind} item={adding.item} options={adding.options} onClose={() => setAdding(null)} onAdded={added} />}
    </div>
  )
}
