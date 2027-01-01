import { useCallback, useEffect, useRef, useState, type ChangeEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Camera, Check, Footprints, LoaderCircle } from 'lucide-react'
import { ConfirmDialog } from '../../components/ui/dialog'
import { formatDate } from '../../utils/formatDate'
import { pictureToDataURL } from '../trips/pictures'
import { api, photoPicture, SockError, sockPicture, type Sock, type Socks } from './api'
import Review from './Review'

const POLL_MS = 2500
const PHOTO_SIDE = 2400
const OLD_MS = 91 * 24 * 3600_000

function Waiting({ socks, busy, onPair, onRemove }: {
  socks: Sock[]; busy: boolean; onPair: (ids: [number, number]) => Promise<void>; onRemove: (ids: number[]) => Promise<void>
}) {
  const { t } = useTranslation('socks')
  const [picked, setPicked] = useState<number[]>([])
  const [removing, setRemoving] = useState(false)
  // When the page opened is close enough for counting months.
  const [openedAt] = useState(() => Date.now())
  const isOld = (s: Sock) => openedAt - Date.parse(s.since) > OLD_MS
  const old = socks.filter(isOld)
  // A sock that left the list meanwhile is no longer picked.
  const selected = picked.filter(id => socks.some(s => s.id === id))

  return (
    <section>
      <h2 className="text-lg font-semibold text-white">{t('waiting')} {socks.length > 0 && <span className="font-normal text-gray-400">{socks.length}</span>}</h2>
      <p className="text-sm text-gray-400">{socks.length > 0 ? t('selectHint') : t('empty')}</p>
      {old.length > 0 && (
        <p className="mt-2 text-sm text-amber-300">{t('old', { count: old.length })}{' '}
          <button type="button" onClick={() => setPicked(old.map(s => s.id))} className="cursor-pointer underline">{t('selectOld')}</button>
        </p>
      )}
      <ul className="mt-3 grid grid-cols-4 gap-2 sm:grid-cols-6 lg:grid-cols-9">
        {socks.map(s => {
          const on = selected.includes(s.id)
          return (
            <li key={s.id}>
              <button
                type="button"
                aria-pressed={on}
                aria-label={s.description || t('sock')}
                onClick={() => setPicked(on ? selected.filter(id => id !== s.id) : [...selected, s.id])}
                className={`relative block w-full cursor-pointer overflow-hidden rounded-lg border-2 ${on ? 'border-blue-400' : 'border-transparent'}`}
              >
                <img src={sockPicture(s.id)} alt="" loading="lazy" className="h-32 w-full bg-gray-900 object-cover" />
                {on && <Check size={20} className="absolute right-1 top-1 rounded-full bg-blue-500 p-0.5 text-white" aria-hidden="true" />}
              </button>
              <p className={`mt-0.5 text-center text-xs ${isOld(s) ? 'text-amber-300' : 'text-gray-500'}`}>{formatDate(s.since, { day: 'numeric', month: 'short' })}</p>
            </li>
          )
        })}
      </ul>
      {selected.length > 0 && (
        <div className="sticky bottom-3 mt-3 flex flex-wrap items-center gap-2 rounded-xl border border-gray-700 bg-gray-900 p-3 text-sm shadow-lg">
          <span className="mr-auto text-gray-300">{t('selected', { count: selected.length })}</span>
          {selected.length === 2 && (
            <button type="button" disabled={busy} onClick={() => { void onPair([selected[0], selected[1]]) }} className="cursor-pointer rounded-lg bg-green-700 px-3 py-2 text-white hover:bg-green-600 disabled:opacity-50">{t('pairThese')}</button>
          )}
          <button type="button" disabled={busy} onClick={() => setRemoving(true)} className="cursor-pointer rounded-lg bg-gray-700 px-3 py-2 text-red-300 hover:bg-gray-600 disabled:opacity-50">{t('remove')}</button>
          <button type="button" onClick={() => setPicked([])} className="cursor-pointer px-2 py-2 text-gray-400 hover:text-white">{t('cancel')}</button>
        </div>
      )}
      <ConfirmDialog open={removing} onClose={() => setRemoving(false)} onConfirm={() => onRemove(selected)} title={t('removeTitle', { count: selected.length })} message={t('removeText')} confirmLabel={t('remove')} />
    </section>
  )
}

/** Partners for single socks: photograph a batch, see what matches the waiting ones. */
export default function SocksPage() {
  const { t } = useTranslation('socks')
  const [data, setData] = useState<Socks | null>(null)
  const [loadFailed, setLoadFailed] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [dropping, setDropping] = useState(false)
  const file = useRef<HTMLInputElement>(null)

  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      const d = await api.list(signal)
      if (signal?.aborted) return
      setData(d)
      setLoadFailed(false)
    } catch {
      if (!signal?.aborted) setLoadFailed(true)
    }
  }, [])
  useEffect(() => {
    const c = new AbortController()
    api.list(c.signal).then(setData).catch(() => { if (!c.signal.aborted) setLoadFailed(true) })
    return () => c.abort()
  }, [])
  const isReading = data?.photo?.state === 'reading'
  useEffect(() => {
    if (!isReading) return
    const c = new AbortController()
    const timer = setInterval(() => { void load(c.signal) }, POLL_MS)
    return () => { clearInterval(timer); c.abort() }
  }, [isReading, load])

  const run = async (action: () => Promise<unknown>) => {
    setBusy(true)
    setError('')
    try {
      await action()
    } catch (e) {
      const status = e instanceof SockError ? e.status : 0
      setError(status === 400 ? t('errors.photo') : e instanceof SockError && e.message.startsWith('claude') ? t('errors.claude') : t('errors.other'))
    } finally {
      await load()
      setBusy(false)
    }
  }
  const pick = (e: ChangeEvent<HTMLInputElement>) => {
    const chosen = e.target.files?.[0]
    e.target.value = ''
    if (chosen) void run(async () => api.addPhoto(await pictureToDataURL(chosen, PHOTO_SIDE, true)))
  }

  const photo = data?.photo
  return (
    <div className="mx-auto max-w-5xl space-y-6 p-4 sm:p-6">
      <header>
        <h1 className="flex items-center gap-3 text-2xl font-bold"><Footprints size={26} className="text-blue-400" aria-hidden="true" />{t('title')}</h1>
        {!!data?.pairs && <p className="mt-1 text-sm text-green-300">{t('pairs', { count: data.pairs })}</p>}
      </header>
      {loadFailed && <p role="alert" className="text-sm text-red-300">{t('errors.load')}</p>}
      {error && <p role="alert" className="text-sm text-red-300">{error}</p>}
      {!data && !loadFailed && <div className="h-40 animate-pulse rounded-xl bg-gray-800" role="status" aria-label={t('title')} />}

      {data && !photo && (
        <section className="space-y-3 rounded-xl bg-gray-800 p-4">
          <p className="text-sm text-gray-300">{t('intro')}{data.waiting.length > 0 ? ` ${t('onlyNew')}` : ''}</p>
          <button type="button" disabled={busy} onClick={() => file.current?.click()} className="inline-flex cursor-pointer items-center gap-2 rounded-lg bg-blue-600 px-4 py-2.5 font-medium text-white hover:bg-blue-500 disabled:opacity-50">
            {busy ? <LoaderCircle size={18} className="animate-spin" aria-hidden="true" /> : <Camera size={18} aria-hidden="true" />}
            {busy ? t('sending') : t('take')}
          </button>
          <input ref={file} type="file" accept="image/*" onChange={pick} className="hidden" aria-label={t('take')} />
        </section>
      )}
      {photo?.state === 'reading' && (
        <section className="space-y-3">
          <div role="status">
            <p className="flex items-center gap-2 text-white"><LoaderCircle size={18} className="animate-spin text-blue-400" aria-hidden="true" />{t('reading')}</p>
            <p className="text-sm text-gray-400">{t('readingHint')}</p>
          </div>
          <img src={photoPicture(photo.id)} alt="" className="w-full rounded-xl opacity-60" />
        </section>
      )}
      {photo?.state === 'failed' && (
        <section className="space-y-3 rounded-xl bg-gray-800 p-4">
          <p role="alert" className="text-sm text-amber-200">{t('failed')}</p>
          <div className="flex gap-3">
            <button type="button" disabled={busy} onClick={() => { void run(() => api.retry(photo.id)) }} className="cursor-pointer rounded-lg bg-blue-600 px-4 py-2 text-sm text-white hover:bg-blue-500 disabled:opacity-50">{t('retry')}</button>
            <button type="button" disabled={busy} onClick={() => setDropping(true)} className="cursor-pointer px-2 py-2 text-sm text-gray-400 hover:text-white">{t('drop')}</button>
          </div>
        </section>
      )}
      {photo?.state === 'review' && data && (
        <Review key={photo.id} photo={photo} waiting={data.waiting} busy={busy} onSettle={(pairs, out) => { void run(() => api.settle(photo.id, pairs, out)) }} onDrop={() => setDropping(true)} />
      )}

      {data && <Waiting socks={data.waiting} busy={busy} onPair={ids => run(() => api.pair(ids))} onRemove={ids => run(() => api.remove(ids))} />}
      {photo && (
        <ConfirmDialog open={dropping} onClose={() => setDropping(false)} onConfirm={() => run(() => api.drop(photo.id))} title={t('dropTitle')} message={t('dropText')} confirmLabel={t('drop')} />
      )}
    </div>
  )
}
