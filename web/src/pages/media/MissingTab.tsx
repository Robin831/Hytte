import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Download as DownloadIcon, ListFilter, Search } from 'lucide-react'
import { Dialog, DialogBody, DialogHeader } from '../../components/ui/dialog'
import { formatDate } from '../../utils/formatDate'
import { api, type MediaTitle, type Missing, type Release } from './api'
import { dayOf, errorText, formatSize } from './format'
import Problems from './Problems'

function ReleasesDialog({ item, onClose, onGrabbed }: { item: MediaTitle; onClose: () => void; onGrabbed: () => void }) {
  const { t } = useTranslation('media')
  const [releases, setReleases] = useState<Release[] | null>(null)
  const [error, setError] = useState('')
  const [grabbing, setGrabbing] = useState('')

  useEffect(() => {
    const c = new AbortController()
    api.releases(item.kind, item.id, c.signal)
      .then(setReleases)
      .catch(e => { if (!c.signal.aborted) setError(errorText(e, t)) })
    return () => c.abort()
  }, [item, t])

  const grab = async (r: Release) => {
    setGrabbing(r.guid)
    setError('')
    try {
      await api.grab(item.kind, r)
      onGrabbed()
    } catch (e) {
      setError(errorText(e, t))
      setGrabbing('')
    }
  }
  return (
    <Dialog open onClose={onClose} maxWidth="max-w-2xl" aria-labelledby="media-releases-title">
      <DialogHeader id="media-releases-title" title={item.title} onClose={onClose} />
      <DialogBody className="px-4">
        {item.detail && <p className="mb-3 text-sm text-gray-400">{item.detail}</p>}
        {error && <p role="alert" className="mb-3 text-sm text-red-300">{error}</p>}
        {!releases && !error && <p role="status" className="text-sm text-gray-400">{t('releases.searching')}</p>}
        {releases?.length === 0 && <p className="text-sm text-gray-400">{t('releases.none')}</p>}
        <ul className="divide-y divide-gray-800">
          {releases?.map(r => (
            <li key={`${r.indexer_id}-${r.guid}`} className="flex items-start gap-3 py-3">
              <div className="min-w-0 flex-1">
                <p className={`break-all text-sm ${r.approved ? 'text-white' : 'text-gray-400'}`}>{r.title}</p>
                <p className="mt-0.5 flex flex-wrap gap-x-2 text-xs text-gray-400">
                  <span className="text-blue-300">{r.quality}</span>
                  <span>{formatSize(r.size_mb)}</span>
                  <span>{t('releases.age', { count: r.age_days })}</span>
                  <span>{r.indexer}</span>
                </p>
                {r.reasons.length > 0 && <p className="mt-0.5 break-words text-xs text-amber-300">{r.reasons.join(' · ')}</p>}
              </div>
              <button type="button" disabled={grabbing !== ''} onClick={() => { void grab(r) }} aria-label={t('releases.grabOne', { title: r.title })} className="shrink-0 cursor-pointer rounded-lg bg-gray-700 p-2 text-white hover:bg-gray-600 disabled:opacity-50">
                <DownloadIcon size={18} aria-hidden="true" />
              </button>
            </li>
          ))}
        </ul>
      </DialogBody>
    </Dialog>
  )
}

export default function MissingTab() {
  const { t } = useTranslation('media')
  const [data, setData] = useState<Missing | null>(null)
  const [error, setError] = useState('')
  const [note, setNote] = useState('')
  const [choosing, setChoosing] = useState<MediaTitle | null>(null)

  useEffect(() => {
    const c = new AbortController()
    api.missing(c.signal).then(setData).catch(e => { if (!c.signal.aborted) setError(errorText(e, t)) })
    return () => c.abort()
  }, [t])

  const searchNow = async (m: MediaTitle) => {
    setError('')
    setNote('')
    try {
      await api.searchNow(m.kind, m.id)
      setNote(t('missing.started', { title: m.title }))
    } catch (e) {
      setError(errorText(e, t))
    }
  }

  const list = (title: string, items: MediaTitle[], total: number) => items.length > 0 && (
    <section className="rounded-xl bg-gray-800 p-4">
      <h2 className="text-xs uppercase tracking-wide text-gray-400">{title}</h2>
      {total > items.length && <p className="mt-1 text-xs text-gray-500">{t('missing.newest', { shown: items.length, total })}</p>}
      <ul className="mt-2 divide-y divide-gray-700">
        {items.map(m => (
          <li key={m.id} className="flex items-center gap-1 py-2">
            <div className="min-w-0 flex-1">
              <p className="truncate text-sm text-white">{m.title}</p>
              <p className="truncate text-xs text-gray-400">
                {[m.detail, m.date && formatDate(`${dayOf(m.date)}T12:00:00`, { day: 'numeric', month: 'short', year: 'numeric' })].filter(Boolean).join(' · ')}
              </p>
            </div>
            <button type="button" title={t('missing.auto')} aria-label={t('missing.autoOne', { title: m.title })} onClick={() => { void searchNow(m) }} className="cursor-pointer rounded-lg p-2.5 text-gray-300 hover:bg-gray-700 hover:text-white">
              <Search size={17} aria-hidden="true" />
            </button>
            <button type="button" title={t('missing.choose')} aria-label={t('missing.chooseOne', { title: m.title })} onClick={() => setChoosing(m)} className="cursor-pointer rounded-lg p-2.5 text-gray-300 hover:bg-gray-700 hover:text-white">
              <ListFilter size={17} aria-hidden="true" />
            </button>
          </li>
        ))}
      </ul>
    </section>
  )

  if (!data) {
    return error
      ? <p role="alert" className="text-sm text-red-300">{error}</p>
      : <div className="h-40 animate-pulse rounded-xl bg-gray-800" role="status" aria-label={t('loading')} />
  }
  return (
    <div className="space-y-4">
      <p className="text-sm text-gray-400">{t('missing.hint')}</p>
      <Problems problems={data.problems} />
      {error && <p role="alert" className="text-sm text-red-300">{error}</p>}
      {note && <p role="status" className="text-sm text-green-300">{note}</p>}
      {data.episodes.length + data.movies.length === 0 && <p className="text-sm text-gray-400">{t('missing.none')}</p>}
      <div className="grid items-start grid-cols-1 gap-4 lg:grid-cols-2">
        {list(t('missing.episodes'), data.episodes, data.episode_count)}
        {list(t('missing.movies'), data.movies, data.movie_count)}
      </div>
      {choosing && (
        <ReleasesDialog
          item={choosing}
          onClose={() => setChoosing(null)}
          onGrabbed={() => { setNote(t('missing.grabbed', { title: choosing.title })); setChoosing(null) }}
        />
      )}
    </div>
  )
}
