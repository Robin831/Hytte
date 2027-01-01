import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Bell, BellOff, BellRing, X } from 'lucide-react'
import { isPushSubscribed, isPushSupported, subscribeToPush } from '../../push'

type Status = 'checking' | 'unsupported' | 'off' | 'blocked' | 'on'

const HIDDEN_KEY = 'hytte-chat-notifications-hidden'

async function currentStatus(): Promise<Status> {
  if (!isPushSupported() || typeof Notification === 'undefined') return 'unsupported'
  if (Notification.permission === 'denied') return 'blocked'
  if (Notification.permission !== 'granted' || !(await isPushSubscribed())) return 'off'
  // Saving it again is harmless, and repairs a phone the server has forgotten
  // or that somebody else was signed in on.
  return (await subscribeToPush()) ? 'on' : 'off'
}

/**
 * Gets this phone to ring. Without notifications nobody notices a message or a
 * call, so it asks until they are on or the card is closed.
 */
export default function ChatNotifications() {
  const { t } = useTranslation('familyChat')
  const [status, setStatus] = useState<Status>('checking')
  const [hidden, setHidden] = useState(() => localStorage.getItem(HIDDEN_KEY) === '1')
  const [busy, setBusy] = useState(false)
  // Set by the buttons here, so the "it works" card doesn't greet every visit.
  const [justTurnedOn, setJustTurnedOn] = useState(false)
  const [note, setNote] = useState('')

  useEffect(() => {
    let gone = false
    const check = () => {
      void currentStatus().then(s => { if (!gone) setStatus(s) })
    }
    check()
    // Somebody coming back from the phone's settings has just changed it.
    const onVisible = () => { if (document.visibilityState === 'visible') check() }
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      gone = true
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [])

  const sendTest = async () => {
    setBusy(true)
    setNote('')
    try {
      const res = await fetch('/api/push/test', {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ title: t('title'), body: t('notifications.testBody'), url: '/family-chat' }),
      })
      setNote(t(res.ok ? 'notifications.testSent' : 'notifications.testFailed'))
    } catch {
      setNote(t('notifications.testFailed'))
    } finally {
      setBusy(false)
    }
  }

  const turnOn = async () => {
    setBusy(true)
    setNote('')
    const permission = await Notification.requestPermission()
    if (permission === 'denied') {
      setStatus('blocked')
    } else if (permission === 'granted') {
      if (await subscribeToPush()) {
        setStatus('on')
        setJustTurnedOn(true)
        await sendTest()
      } else {
        setNote(t('notifications.failed'))
      }
    }
    setBusy(false)
  }

  const close = () => {
    if (status !== 'on') localStorage.setItem(HIDDEN_KEY, '1')
    setHidden(true)
    setJustTurnedOn(false)
  }

  if (status === 'checking' || status === 'unsupported') return null
  if (status === 'on' && !justTurnedOn) return null
  if (hidden && !justTurnedOn) {
    return (
      <button
        type="button"
        onClick={() => { localStorage.removeItem(HIDDEN_KEY); setHidden(false) }}
        className="flex w-full cursor-pointer items-center gap-2 border-b border-gray-800 px-4 py-2 text-left text-xs text-amber-300 hover:bg-gray-900"
      >
        <BellOff size={14} aria-hidden="true" />
        {t('notifications.offShort')}
      </button>
    )
  }

  const Icon = status === 'on' ? BellRing : status === 'blocked' ? BellOff : Bell
  return (
    <section className="relative m-3 rounded-xl border border-blue-800 bg-blue-950/60 p-4 pr-10" aria-live="polite">
      <button
        type="button"
        onClick={close}
        aria-label={t('notifications.close')}
        className="absolute right-2 top-2 cursor-pointer p-1.5 text-gray-400 hover:text-white"
      >
        <X size={16} aria-hidden="true" />
      </button>
      <h2 className="flex items-center gap-2 font-medium text-white">
        <Icon size={18} className="shrink-0 text-blue-300" aria-hidden="true" />
        {status === 'on' ? t('notifications.onTitle') : status === 'blocked' ? t('notifications.blockedTitle') : t('notifications.offTitle')}
      </h2>
      <p className="mt-1 text-sm text-gray-300">
        {status === 'on' ? t('notifications.onHint') : status === 'blocked' ? t('notifications.blockedHint') : t('notifications.offHint')}
      </p>
      {status !== 'blocked' && (
        <button
          type="button"
          disabled={busy}
          onClick={() => { void (status === 'on' ? sendTest() : turnOn()) }}
          className="mt-3 cursor-pointer rounded-lg bg-blue-600 px-4 py-2 text-sm font-medium text-white transition-colors hover:bg-blue-500 disabled:opacity-60"
        >
          {status === 'on' ? t('notifications.testAgain') : t('notifications.turnOn')}
        </button>
      )}
      {note && <p className="mt-2 text-sm text-gray-200">{note}</p>}
    </section>
  )
}
