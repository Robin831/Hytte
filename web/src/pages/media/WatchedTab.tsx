import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Clapperboard, Tv } from 'lucide-react'
import { api, type WatchProgress, type Watched, type WatchedPage } from './api'
import { clock, dayLabel, errorText } from './format'
import { toLocalDateString } from '../../utils/formatDate'
import Problems from './Problems'

const card = 'rounded-xl bg-gray-800 p-4'
const heading = 'text-xs uppercase tracking-wide text-gray-400'
/** Series under way can be many; the latest are the interesting ones. */
const SERIES_SHOWN = 8

function KindIcon({ kind }: { kind: Watched['kind'] }) {
  const { t } = useTranslation('media')
  const Icon = kind === 'movie' ? Clapperboard : Tv
  return <Icon size={16} className="mt-0.5 shrink-0 text-gray-500" aria-label={kind === 'movie' ? t('kind.movie') : t('kind.episode')} />
}

function Mine({ data }: { data: WatchProgress }) {
  const { t } = useTranslation('media')
  const [all, setAll] = useState(false)
  const series = all ? data.series : data.series.slice(0, SERIES_SHOWN)
  return (
    <>
      {data.next.length > 0 && (
        <section className={card}>
          <h2 className={heading}>{t('watched.continue')}</h2>
          <ul className="mt-3 space-y-3">
            {data.next.map((n, i) => (
              <li key={i} className="flex gap-2 text-sm">
                <KindIcon kind={n.kind} />
                <div className="min-w-0 flex-1">
                  <p className="truncate text-white">{n.title}</p>
                  <p className="truncate text-xs text-gray-400">{n.detail}</p>
                  {n.progress > 0 && (
                    <div className="mt-1.5 h-1 overflow-hidden rounded-full bg-gray-700"><div className="h-full bg-green-500" style={{ width: `${n.progress}%` }} /></div>
                  )}
                </div>
                <span className="shrink-0 text-xs text-gray-400">{n.left_min ? t('watched.minutesLeft', { count: n.left_min }) : t('watched.next')}</span>
              </li>
            ))}
          </ul>
        </section>
      )}
      {data.series.length > 0 && (
        <section className={card}>
          <h2 className={heading}>{t('watched.series')}</h2>
          <ul className="mt-3 space-y-3">
            {series.map((s, i) => (
              <li key={i} className="text-sm">
                <p className="flex gap-2"><span className="min-w-0 flex-1 truncate text-white">{s.title}</span><span className="shrink-0 text-gray-400">{t('watched.seen', { seen: s.seen, total: s.episodes })}</span></p>
                <div className="mt-1.5 h-1 overflow-hidden rounded-full bg-gray-700"><div className="h-full bg-blue-500" style={{ width: `${(100 * s.seen) / s.episodes}%` }} /></div>
              </li>
            ))}
          </ul>
          {data.series.length > SERIES_SHOWN && (
            <button type="button" onClick={() => setAll(a => !a)} className="mt-3 cursor-pointer text-sm text-blue-400 hover:text-blue-300">
              {all ? t('watched.fewer') : t('watched.all', { count: data.series.length })}
            </button>
          )}
        </section>
      )}
      {data.next.length + data.series.length > 0 && <p className="text-xs text-gray-500">{t('watched.mineHint')}</p>}
    </>
  )
}

export default function WatchedTab() {
  const { t } = useTranslation('media')
  const [account, setAccount] = useState<number | null>(null)
  const [page, setPage] = useState<WatchedPage | null>(null)
  const [mine, setMine] = useState<WatchProgress | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    const c = new AbortController()
    api.watched(account, 0, c.signal).then(p => { setPage(p); setError('') }).catch(e => { if (!c.signal.aborted) setError(errorText(e, t)) })
    return () => c.abort()
  }, [account, t])
  useEffect(() => {
    const c = new AbortController()
    // The history stands on its own if this fails; its problems show there.
    api.progress(c.signal).then(setMine).catch(() => {})
    return () => c.abort()
  }, [])

  const more = async () => {
    if (!page) return
    setBusy(true)
    try {
      const next = await api.watched(account, page.entries.length)
      setPage({ ...next, entries: [...page.entries, ...next.entries], problems: page.problems })
    } catch (e) {
      setError(errorText(e, t))
    } finally {
      setBusy(false)
    }
  }

  if (!page) {
    return error
      ? <p role="alert" className="text-sm text-red-300">{error}</p>
      : <div className="h-40 animate-pulse rounded-xl bg-gray-800" role="status" aria-label={t('loading')} />
  }
  if (page.problems.plex?.code === 'not_configured' && page.entries.length === 0) {
    return <p className="text-sm text-gray-400">{t('watched.needsPlex')}</p>
  }
  const days = new Map<string, Watched[]>()
  for (const e of page.entries) {
    const day = toLocalDateString(new Date(e.at))
    days.set(day, [...(days.get(day) ?? []), e])
  }
  const chip = (id: number | null, name: string) => (
    <button
      key={id ?? 'all'}
      type="button"
      aria-pressed={account === id}
      onClick={() => setAccount(id)}
      className={`cursor-pointer rounded-full px-3 py-1 text-sm ${account === id ? 'bg-blue-600 text-white' : 'bg-gray-700 text-gray-300 hover:text-white'}`}
    >
      {name}
    </button>
  )
  return (
    <div className="space-y-4">
      <Problems problems={{ ...mine?.problems, ...page.problems }} />
      {error && <p role="alert" className="text-sm text-red-300">{error}</p>}
      <div className="grid items-start grid-cols-1 gap-4 lg:grid-cols-2">
        {mine && mine.next.length + mine.series.length > 0 && <div className="space-y-4"><Mine data={mine} /></div>}
        <section className={card}>
          <h2 className={heading}>{t('watched.history')}</h2>
          {page.people.length > 1 && (
            <div className="mt-3 flex flex-wrap gap-2">
              {chip(null, t('watched.everyone'))}
              {page.people.map(p => chip(p.id, p.name || t('watched.unknown')))}
            </div>
          )}
          {page.entries.length === 0 && <p className="mt-3 text-sm text-gray-400">{t('watched.empty')}</p>}
          <div className="mt-3 space-y-3">
            {[...days].map(([day, list]) => (
              <div key={day}>
                <h3 className="text-sm font-medium text-blue-300 first-letter:uppercase">{dayLabel(day, t)}</h3>
                <ul className="mt-1 space-y-2">
                  {list.map((e, i) => (
                    <li key={`${e.at}-${e.account_id}-${i}`} className="flex gap-2 text-sm">
                      <KindIcon kind={e.kind} />
                      <div className="min-w-0 flex-1">
                        <p className="truncate"><span className="text-gray-100">{e.title}</span> <span className="text-gray-400">{e.detail}</span></p>
                        {account === null && <p className="truncate text-xs text-gray-500">{e.person || t('watched.unknown')}</p>}
                      </div>
                      <span className="shrink-0 tabular-nums text-gray-500">{clock(e.at)}</span>
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </div>
          {page.more && (
            <button type="button" disabled={busy} onClick={() => { void more() }} className="mt-4 cursor-pointer rounded-lg bg-gray-700 px-4 py-2 text-sm text-white hover:bg-gray-600 disabled:opacity-50">{t('watched.more')}</button>
          )}
        </section>
      </div>
    </div>
  )
}
