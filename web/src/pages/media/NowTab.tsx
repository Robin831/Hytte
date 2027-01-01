import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  ArrowUpToLine, CheckCircle2, Clapperboard, EllipsisVertical, HardDrive, Pause, Play, RotateCcw, Trash2, Tv, TriangleAlert,
} from 'lucide-react'
import { Dialog, DialogBody, DialogFooter, DialogHeader } from '../../components/ui/dialog'
import { formatNumber } from '../../utils/formatDate'
import {
  api, nothingSetUp, type Download, type DownloadAction, type DownloadState, type MediaTitle, type Priority,
} from './api'
import { clock, dayLabel, dayOf, errorText, formatLeft, formatSize, formatSpeed } from './format'
import Problems from './Problems'
import { usePoll } from './usePoll'

const card = 'rounded-xl bg-gray-800 p-4'
const heading = 'mb-3 text-xs uppercase tracking-wide text-gray-400'
const iconButton = 'cursor-pointer rounded-lg p-2 text-gray-300 hover:bg-gray-700 hover:text-white disabled:opacity-50'

const BAR: Record<DownloadState, string> = {
  downloading: 'bg-blue-500', queued: 'bg-gray-500', paused: 'bg-amber-500', unpacking: 'bg-purple-500',
  importing: 'bg-purple-500', waiting: 'bg-amber-500', failed: 'bg-red-500',
}

function useStateLabel() {
  const { t } = useTranslation('media')
  return (s: DownloadState) => {
    switch (s) {
      case 'downloading': return t('state.downloading')
      case 'paused': return t('state.paused')
      case 'unpacking': return t('state.unpacking')
      case 'importing': return t('state.importing')
      case 'waiting': return t('state.waiting')
      case 'failed': return t('state.failed')
      default: return t('state.queued')
    }
  }
}

function Row({ d, busy, act, onRemove }: { d: Download; busy: boolean; act: (a: DownloadAction) => void; onRemove: () => void }) {
  const { t } = useTranslation('media')
  const label = useStateLabel()
  const [open, setOpen] = useState(false)
  const done = d.size_mb > 0 ? Math.round(100 * (1 - d.left_mb / d.size_mb)) : 0
  // SABnzbd can only steer what is still in its own queue.
  const inQueue = d.id !== '' && (d.state === 'downloading' || d.state === 'queued' || d.state === 'paused')
  const canRemove = d.id !== '' ? d.state !== 'unpacking' || !!d.source_id : !!d.source_id
  const action = 'cursor-pointer inline-flex items-center gap-1.5 rounded-lg bg-gray-700 px-3 py-2 text-sm text-gray-100 hover:bg-gray-600 disabled:opacity-50'
  return (
    <li className="py-3">
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <p className="truncate font-medium text-white">{d.title}</p>
          {d.detail && <p className="truncate text-sm text-gray-400">{d.detail}</p>}
        </div>
        {(inQueue || canRemove) && (
          <button type="button" className={iconButton} aria-expanded={open} aria-label={t('actions.more', { title: d.title })} onClick={() => setOpen(o => !o)}>
            <EllipsisVertical size={18} aria-hidden="true" />
          </button>
        )}
      </div>
      <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-gray-700" role="progressbar" aria-valuenow={done} aria-valuemin={0} aria-valuemax={100} aria-label={d.title}>
        <div className={`h-full ${BAR[d.state]}`} style={{ width: `${done}%` }} />
      </div>
      <p className="mt-1 flex flex-wrap gap-x-2 text-xs text-gray-400">
        <span>{label(d.state)}</span>
        <span>{done} %</span>
        {d.size_mb > 0 && <span>{formatSize(d.size_mb)}</span>}
        {d.state === 'downloading' && d.time_left && <span>{t('left', { time: formatLeft(d.time_left) })}</span>}
        {d.priority === 'high' && <span className="text-blue-300">{t('priority.high')}</span>}
        {d.priority === 'low' && <span>{t('priority.low')}</span>}
      </p>
      {d.problem && <p className="mt-1 break-words text-xs text-amber-300">{d.problem}</p>}
      {open && (
        <div className="mt-3 space-y-3">
          {d.release && <p className="break-all text-xs text-gray-500">{d.release}</p>}
          <div className="flex flex-wrap gap-2">
            {inQueue && (
              <>
                <button type="button" disabled={busy} className={action} onClick={() => act({ action: d.state === 'paused' ? 'resume' : 'pause', id: d.id })}>
                  {d.state === 'paused' ? <Play size={15} aria-hidden="true" /> : <Pause size={15} aria-hidden="true" />}
                  {d.state === 'paused' ? t('actions.resume') : t('actions.pause')}
                </button>
                <button type="button" disabled={busy} className={action} onClick={() => act({ action: 'top', id: d.id })}>
                  <ArrowUpToLine size={15} aria-hidden="true" />{t('actions.top')}
                </button>
                <label className={action}>
                  {t('priority.label')}
                  <select
                    disabled={busy}
                    value={d.priority === 'high' || d.priority === 'low' ? d.priority : 'normal'}
                    onChange={e => act({ action: 'priority', id: d.id, priority: e.target.value as Priority })}
                    className="rounded bg-gray-900 px-1 py-0.5"
                  >
                    <option value="high">{t('priority.high')}</option>
                    <option value="normal">{t('priority.normal')}</option>
                    <option value="low">{t('priority.low')}</option>
                  </select>
                </label>
              </>
            )}
            {canRemove && (
              <button type="button" disabled={busy} className={`${action} text-red-300`} onClick={onRemove}>
                <Trash2 size={15} aria-hidden="true" />{t('actions.remove')}
              </button>
            )}
          </div>
        </div>
      )}
    </li>
  )
}

/** Asks before anything is deleted, and offers to look for another version. */
function RemoveDialog({ d, busy, act, onClose }: { d: Download; busy: boolean; act: (a: DownloadAction) => void; onClose: () => void }) {
  const { t } = useTranslation('media')
  const fromSource = !!d.source_id
  const remove = (another: boolean) => act(
    d.state === 'failed' && !fromSource
      ? { action: 'remove_failed', id: d.id }
      : { action: 'remove', id: d.id, source: d.source, source_id: d.source_id, another },
  )
  return (
    <Dialog open onClose={onClose} maxWidth="max-w-sm" aria-labelledby="media-remove-title">
      <DialogHeader id="media-remove-title" title={t('remove.title')} onClose={onClose} />
      <DialogBody className="space-y-2 text-sm text-gray-300">
        <p className="break-words font-medium text-white">{d.title}{d.detail ? ` · ${d.detail}` : ''}</p>
        <p>{t('remove.text')}</p>
        {fromSource && <p>{t('remove.anotherHint')}</p>}
      </DialogBody>
      <DialogFooter className="flex-wrap">
        <button type="button" disabled={busy} onClick={onClose} className="cursor-pointer px-3 py-2 text-sm text-gray-300 hover:text-white">{t('remove.keep')}</button>
        {fromSource && (
          <button type="button" disabled={busy} onClick={() => remove(true)} className="cursor-pointer rounded bg-gray-700 px-3 py-2 text-sm text-white hover:bg-gray-600">{t('remove.another')}</button>
        )}
        <button type="button" disabled={busy} onClick={() => remove(false)} className="cursor-pointer rounded bg-red-700 px-3 py-2 text-sm font-medium text-white hover:bg-red-600">{t('remove.confirm')}</button>
      </DialogFooter>
    </Dialog>
  )
}

function Upcoming({ titles }: { titles: MediaTitle[] }) {
  const { t } = useTranslation('media')
  const release = (m: MediaTitle) => m.release === 'cinema' ? t('release.cinema') : m.release === 'physical' ? t('release.physical') : t('release.digital')
  const days = new Map<string, MediaTitle[]>()
  for (const m of titles) {
    if (!m.date) continue
    const day = dayOf(m.date)
    days.set(day, [...(days.get(day) ?? []), m])
  }
  if (days.size === 0) return <p className="text-sm text-gray-400">{t('upcoming.empty')}</p>
  return (
    <div className="space-y-3">
      {[...days].sort(([a], [b]) => a.localeCompare(b)).map(([day, list]) => (
        <div key={day}>
          <h3 className="text-sm font-medium text-blue-300 first-letter:uppercase">{dayLabel(day, t)}</h3>
          <ul className="mt-1 space-y-1.5">
            {list.map(m => (
              <li key={`${m.kind}-${m.id}-${m.release ?? ''}`} className="flex items-start gap-2 text-sm">
                {m.kind === 'movie'
                  ? <Clapperboard size={16} className="mt-0.5 shrink-0 text-gray-500" aria-label={t('kind.movie')} />
                  : <Tv size={16} className="mt-0.5 shrink-0 text-gray-500" aria-label={t('kind.episode')} />}
                <span className="min-w-0 flex-1">
                  <span className="text-gray-100">{m.title}</span>{' '}
                  <span className="text-gray-400">{m.kind === 'movie' ? release(m) : m.detail}</span>
                </span>
                {m.has_file
                  ? <CheckCircle2 size={16} className="mt-0.5 shrink-0 text-green-400" aria-label={t('upcoming.have')} />
                  : m.kind === 'episode' && <span className="shrink-0 tabular-nums text-gray-500">{clock(m.date!)}</span>}
              </li>
            ))}
          </ul>
        </div>
      ))}
    </div>
  )
}

export default function NowTab({ onSetUp }: { onSetUp: () => void }) {
  const { t } = useTranslation('media')
  const downloads = usePoll(api.downloads, 5_000)
  const overview = usePoll(api.overview, 60_000)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [removing, setRemoving] = useState<Download | null>(null)

  const act = async (a: DownloadAction) => {
    setBusy(true)
    setError('')
    try {
      await api.act(a)
    } catch (e) {
      setError(errorText(e, t))
    } finally {
      setBusy(false)
      setRemoving(null)
      downloads.reload()
    }
  }

  const d = downloads.data
  const o = overview.data
  if (!d) {
    return downloads.failed
      ? <p className="text-sm text-red-300">{t('problem.offline')}</p>
      : <div className="h-40 animate-pulse rounded-xl bg-gray-800" role="status" aria-label={t('loading')} />
  }
  if (nothingSetUp(d.problems)) {
    return (
      <div className={`${card} space-y-3`}>
        <p className="text-gray-200">{t('setUp.text')}</p>
        <button type="button" onClick={onSetUp} className="cursor-pointer rounded-lg bg-blue-600 px-4 py-2 text-sm font-medium text-white hover:bg-blue-500">{t('setUp.button')}</button>
      </div>
    )
  }
  const sabReady = !d.problems.sabnzbd
  return (
    <div className="space-y-4">
      <Problems problems={{ ...o?.problems, ...d.problems }} />
      {error && <p role="alert" className="rounded-lg border border-red-800 bg-red-950/50 p-3 text-sm text-red-200">{error}</p>}
      {downloads.failed && <p className="text-sm text-amber-300">{t('stale')}</p>}

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <section className={card}>
          <div className="flex items-center gap-3">
            <div className="min-w-0 flex-1">
              <h2 className="text-xs uppercase tracking-wide text-gray-400">{t('downloads.title')}</h2>
              <p className="text-lg font-semibold tabular-nums">
                {d.paused ? t('downloads.paused') : d.speed_kbps > 0 ? formatSpeed(d.speed_kbps) : t('downloads.idle')}
              </p>
              {d.left_mb > 0 && (
                <p className="text-sm text-gray-400">
                  {t('downloads.remaining', { size: formatSize(d.left_mb) })}
                  {!d.paused && d.time_left ? ` · ${t('left', { time: formatLeft(d.time_left) })}` : ''}
                </p>
              )}
            </div>
            {sabReady && (
              <button
                type="button"
                disabled={busy}
                onClick={() => { void act({ action: d.paused ? 'resume_all' : 'pause_all' }) }}
                className="inline-flex cursor-pointer items-center gap-2 rounded-lg bg-gray-700 px-3 py-2 text-sm hover:bg-gray-600 disabled:opacity-50"
              >
                {d.paused ? <Play size={16} aria-hidden="true" /> : <Pause size={16} aria-hidden="true" />}
                {d.paused ? t('downloads.resumeAll') : t('downloads.pauseAll')}
              </button>
            )}
          </div>
          {d.items.length === 0
            ? <p className="mt-3 text-sm text-gray-400">{t('downloads.empty')}</p>
            : (
              <ul className="mt-2 divide-y divide-gray-700">
                {d.items.map(it => (
                  <Row key={it.id || `${it.source}-${it.source_id}`} d={it} busy={busy} act={a => { void act(a) }} onRemove={() => setRemoving(it)} />
                ))}
              </ul>
            )}
        </section>

        <div className="space-y-4">
          {d.failed.length > 0 && (
            <section className={card}>
              <h2 className={heading}>{t('failed.title')}</h2>
              <ul className="divide-y divide-gray-700">
                {d.failed.map(it => (
                  <li key={it.id} className="flex items-start gap-2 py-2">
                    <TriangleAlert size={16} className="mt-1 shrink-0 text-red-400" aria-hidden="true" />
                    <div className="min-w-0 flex-1">
                      <p className="break-words text-sm text-white">{it.title}{it.detail ? ` · ${it.detail}` : ''}</p>
                      {it.problem && <p className="break-words text-xs text-gray-400">{it.problem}</p>}
                    </div>
                    <button type="button" disabled={busy} className={iconButton} title={t('actions.retry')} aria-label={t('actions.retryOne', { title: it.title })} onClick={() => { void act({ action: 'retry', id: it.id }) }}>
                      <RotateCcw size={16} aria-hidden="true" />
                    </button>
                    <button type="button" disabled={busy} className={iconButton} title={t('actions.remove')} aria-label={t('actions.removeOne', { title: it.title })} onClick={() => setRemoving(it)}>
                      <Trash2 size={16} aria-hidden="true" />
                    </button>
                  </li>
                ))}
              </ul>
            </section>
          )}

          {o && o.playing.length > 0 && (
            <section className={card}>
              <h2 className={heading}>{t('playing.title')}</h2>
              <ul className="space-y-3">
                {o.playing.map((p, i) => (
                  <li key={i}>
                    <p className="flex items-center gap-2 text-sm text-white">
                      {p.paused ? <Pause size={14} aria-label={t('state.paused')} /> : <Play size={14} className="text-green-400" aria-hidden="true" />}
                      <span className="min-w-0 truncate">{p.title}{p.detail ? ` · ${p.detail}` : ''}</span>
                    </p>
                    <div className="mt-1.5 h-1 overflow-hidden rounded-full bg-gray-700"><div className="h-full bg-green-500" style={{ width: `${p.progress}%` }} /></div>
                    <p className="mt-1 text-xs text-gray-400">{[p.user, p.player, p.converting ? t('playing.converting') : ''].filter(Boolean).join(' · ')}</p>
                  </li>
                ))}
              </ul>
            </section>
          )}

          <section className={card}>
            <h2 className={heading}>{t('upcoming.title')}</h2>
            {o ? <Upcoming titles={o.upcoming} /> : <div className="h-20 animate-pulse rounded bg-gray-700/50" />}
          </section>

          {o && o.disks.length > 0 && (
            <section className={card}>
              <h2 className={heading}>{t('disk.title')}</h2>
              <ul className="space-y-3">
                {o.disks.map(disk => {
                  const used = 100 * (1 - disk.free_gb / disk.total_gb)
                  return (
                    <li key={disk.label}>
                      <p className="flex items-center gap-2 text-sm">
                        <HardDrive size={15} className="shrink-0 text-gray-500" aria-hidden="true" />
                        <span className="min-w-0 flex-1 truncate">{disk.label}</span>
                        <span className={used > 90 ? 'text-red-300' : 'text-gray-300'}>{t('disk.free', { size: formatSize(disk.free_gb * 1024) })}</span>
                      </p>
                      <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-gray-700" role="img" aria-label={t('disk.used', { percent: formatNumber(Math.round(used)) })}>
                        <div className={`h-full ${used > 90 ? 'bg-red-500' : 'bg-blue-500'}`} style={{ width: `${used}%` }} />
                      </div>
                    </li>
                  )
                })}
              </ul>
            </section>
          )}
        </div>
      </div>
      {removing && <RemoveDialog d={removing} busy={busy} act={a => { void act(a) }} onClose={() => setRemoving(null)} />}
    </div>
  )
}
