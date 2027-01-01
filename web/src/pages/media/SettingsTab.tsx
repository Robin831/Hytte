import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { CheckCircle2, CircleX, LoaderCircle } from 'lucide-react'
import { ConfirmDialog } from '../../components/ui/dialog'
import { api, SERVICE_LABEL, SERVICES, type ServiceName, type Settings, type TestResult } from './api'
import { errorText, problemText } from './format'

const input = 'mt-1 w-full rounded-lg border border-gray-700 bg-gray-900 px-3 py-2 text-white placeholder:text-gray-600'
const primary = 'cursor-pointer rounded-lg bg-blue-600 px-4 py-2 text-sm font-medium text-white hover:bg-blue-500 disabled:opacity-50'
const secondary = 'cursor-pointer rounded-lg bg-gray-700 px-4 py-2 text-sm text-white hover:bg-gray-600 disabled:opacity-50'

/** How long to wait for the user on Plex's page. */
const PLEX_WAIT_MS = 5 * 60_000

type Status = TestResult | 'testing' | undefined

function Outcome({ status }: { status: Status }) {
  const { t } = useTranslation('media')
  if (!status) return null
  if (status === 'testing') {
    return <p role="status" className="flex items-center gap-2 text-sm text-gray-400"><LoaderCircle size={16} className="animate-spin" aria-hidden="true" />{t('settings.testing')}</p>
  }
  if (status.ok) {
    return <p role="status" className="flex items-center gap-2 text-sm text-green-300"><CheckCircle2 size={16} className="shrink-0" aria-hidden="true" />{t('settings.works', { version: status.version })}</p>
  }
  return (
    <p role="alert" className="flex gap-2 text-sm text-red-300">
      <CircleX size={16} className="mt-0.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0 break-words">{status.problem && problemText(status.problem, t)}</span>
    </p>
  )
}

function keyHint(s: ServiceName, t: ReturnType<typeof useTranslation<'media'>>['t']): string {
  if (s === 'sabnzbd') return t('settings.keyHintSab')
  if (s === 'plex') return t('settings.keyHintPlex')
  return t('settings.keyHintArr')
}

function ServiceCard({ name, url: savedUrl, hasKey, status, test, reload }: {
  name: ServiceName; url: string; hasKey: boolean; status: Status
  test: (s: ServiceName) => Promise<void>; reload: () => Promise<void>
}) {
  const { t } = useTranslation('media')
  const [url, setUrl] = useState(savedUrl)
  const [key, setKey] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [removing, setRemoving] = useState(false)
  const [plexLink, setPlexLink] = useState('')
  const [manual, setManual] = useState(name !== 'plex' || savedUrl !== '')
  const gone = useRef(false)
  useEffect(() => {
    gone.current = false
    return () => { gone.current = true }
  }, [])

  const save = async () => {
    setBusy(true)
    setError('')
    try {
      if (url !== savedUrl || key) await api.saveService(name, url, key)
      setKey('')
      await reload()
      await test(name)
    } catch (e) {
      setError(errorText(e, t))
    } finally {
      setBusy(false)
    }
  }

  const signIn = async () => {
    setBusy(true)
    setError('')
    // Opened right away, while the browser still counts it as the user's tap.
    const page = window.open('', '_blank')
    try {
      const pin = await api.plexStart()
      if (page) page.location.href = pin.url
      setPlexLink(pin.url)
      for (const end = Date.now() + PLEX_WAIT_MS; Date.now() < end && !gone.current;) {
        await new Promise(r => setTimeout(r, 2500))
        if (gone.current) return
        if ((await api.plexFinish(pin.id)).done) {
          await reload()
          await test('plex')
          return
        }
      }
      setError(t('settings.plexTimeout'))
    } catch (e) {
      page?.close()
      setError(errorText(e, t))
    } finally {
      setPlexLink('')
      setBusy(false)
    }
  }

  return (
    <section className="space-y-3 rounded-xl bg-gray-800 p-4">
      <h2 className="font-semibold text-white">{SERVICE_LABEL[name]}</h2>
      {name === 'plex' && (
        <div className="space-y-2">
          <p className="text-sm text-gray-400">{t('settings.plexHint')}</p>
          <button type="button" disabled={busy} onClick={() => { void signIn() }} className={primary}>{t('settings.plexSignIn')}</button>
          {plexLink && <p className="text-sm text-gray-300">{t('settings.plexWaiting')}{' '}<a href={plexLink} target="_blank" rel="noreferrer" className="text-blue-400 underline">{t('settings.plexOpen')}</a></p>}
          {!manual && <button type="button" onClick={() => setManual(true)} className="block cursor-pointer text-sm text-blue-400 hover:text-blue-300">{t('settings.plexManual')}</button>}
        </div>
      )}
      {manual && (
        <form className="space-y-3" onSubmit={e => { e.preventDefault(); void save() }}>
          <label className="block text-sm text-gray-300">{t('settings.address')}
            <input type="text" inputMode="url" autoCapitalize="none" autoCorrect="off" spellCheck={false} value={url} onChange={e => setUrl(e.target.value)} placeholder="https://" className={input} />
          </label>
          <label className="block text-sm text-gray-300">{name === 'plex' ? t('settings.token') : t('settings.key')}
            <input type="password" autoComplete="off" value={key} onChange={e => setKey(e.target.value)} placeholder={hasKey ? t('settings.saved') : ''} className={input} />
            <span className="mt-1 block text-xs text-gray-500">{keyHint(name, t)}</span>
          </label>
          <div className="flex flex-wrap gap-2">
            <button type="submit" disabled={busy || !url.trim() || (!hasKey && !key)} className={name === 'plex' ? secondary : primary}>
              {url !== savedUrl || key ? t('settings.saveAndTest') : t('settings.test')}
            </button>
            {savedUrl && <button type="button" disabled={busy} onClick={() => setRemoving(true)} className="cursor-pointer px-3 py-2 text-sm text-gray-400 hover:text-white">{t('settings.disconnect')}</button>}
          </div>
        </form>
      )}
      {url.trim().startsWith('http://') && <p className="text-xs text-amber-300">{t('settings.insecure')}</p>}
      {error && <p role="alert" className="text-sm text-red-300">{error}</p>}
      <Outcome status={status} />
      <ConfirmDialog
        open={removing}
        onClose={() => setRemoving(false)}
        onConfirm={async () => { await api.removeService(name); await reload() }}
        title={t('settings.disconnectTitle', { app: SERVICE_LABEL[name] })}
        message={t('settings.disconnectText')}
        confirmLabel={t('settings.disconnect')}
      />
    </section>
  )
}

export default function SettingsTab() {
  const { t } = useTranslation('media')
  const [settings, setSettings] = useState<Settings | null>(null)
  const [status, setStatus] = useState<Partial<Record<ServiceName, Status>>>({})
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const reload = useCallback(async () => {
    const s = await api.settings()
    setSettings(s)
    setUsername(s.username)
  }, [])

  useEffect(() => {
    const c = new AbortController()
    api.settings(c.signal)
      .then(s => { setSettings(s); setUsername(s.username) })
      .catch(e => { if (!c.signal.aborted) setError(errorText(e, t)) })
    return () => c.abort()
  }, [t])

  const test = useCallback(async (s: ServiceName) => {
    setStatus(all => ({ ...all, [s]: 'testing' }))
    try {
      const r = await api.test(s)
      setStatus(all => ({ ...all, [s]: r }))
    } catch {
      setStatus(all => ({ ...all, [s]: { ok: false, problem: { code: 'unexpected' } } }))
    }
  }, [])

  if (!settings) {
    return error
      ? <p role="alert" className="text-sm text-red-300">{error}</p>
      : <div className="h-40 animate-pulse rounded-xl bg-gray-800" role="status" aria-label={t('loading')} />
  }

  // A new login can change the outcome for every app, so test them all again.
  const saveLogin = async () => {
    setBusy(true)
    setError('')
    try {
      await api.saveLogin(username, password)
      setPassword('')
      await reload()
      await Promise.all(settings.services.filter(s => s.url).map(s => test(s.service)))
    } catch (e) {
      setError(errorText(e, t))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="space-y-4">
      <p className="text-sm text-gray-400">{t('settings.intro')}</p>
      <section className="space-y-3 rounded-xl bg-gray-800 p-4">
        <h2 className="font-semibold text-white">{t('settings.loginTitle')}</h2>
        <p className="text-sm text-gray-400">{t('settings.loginHint')}</p>
        <form className="grid grid-cols-1 gap-3 sm:grid-cols-2" onSubmit={e => { e.preventDefault(); void saveLogin() }}>
          <label className="block text-sm text-gray-300">{t('settings.username')}
            <input type="text" autoComplete="off" autoCapitalize="none" value={username} onChange={e => setUsername(e.target.value)} className={input} />
          </label>
          <label className="block text-sm text-gray-300">{t('settings.password')}
            <input type="password" autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} placeholder={settings.has_password ? t('settings.saved') : ''} className={input} />
          </label>
          <div><button type="submit" disabled={busy || (username === settings.username && !password)} className={primary}>{t('settings.saveLogin')}</button></div>
        </form>
        {error && <p role="alert" className="text-sm text-red-300">{error}</p>}
      </section>
      <div className="grid items-start grid-cols-1 gap-4 lg:grid-cols-2">
        {SERVICES.map(name => {
          const s = settings.services.find(x => x.service === name)
          // The key starts the form afresh when the saved address changes.
          return <ServiceCard key={`${name}-${s?.url}`} name={name} url={s?.url ?? ''} hasKey={s?.has_key ?? false} status={status[name]} test={test} reload={reload} />
        })}
      </div>
    </div>
  )
}
