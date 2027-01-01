import { useTranslation } from 'react-i18next'
import { Download as DownloadIcon, Pause, Play, TriangleAlert } from 'lucide-react'
import Widget from '../Widget'
import WidgetLink from './WidgetLink'
import { source, useWidgetData } from './useWidgetData'
import { api, nothingSetUp } from '../../pages/media/api'
import { formatLeft, formatSpeed } from '../../pages/media/format'

const downloadsSource = source('media-downloads', () => api.downloads())
const overviewSource = source('media-overview', () => api.overview())

/** What the media server is fetching and who is watching. */
export default function MediaWidget() {
  const { t } = useTranslation('dashboard')
  const d = useWidgetData(downloadsSource).data
  const o = useWidgetData(overviewSource).data
  if (!d || nothingSetUp(d.problems)) return null

  const stuck = d.failed.length + d.items.filter(i => i.problem).length
  return (
    <Widget title={t('widgets.media.title')}>
      <p className="flex items-center gap-2 text-base font-semibold">
        {d.paused ? <Pause size={16} className="text-amber-400" aria-hidden="true" /> : <DownloadIcon size={16} className={d.items.length > 0 ? 'text-blue-400' : 'text-gray-500'} aria-hidden="true" />}
        {d.items.length > 0 ? t('widgets.media.downloads', { count: d.items.length }) : t('widgets.media.idle')}
      </p>
      {d.paused && <p className="mt-1 text-sm text-amber-300">{t('widgets.media.paused')}</p>}
      {!d.paused && d.speed_kbps > 0 && (
        <p className="mt-1 text-sm text-gray-400">{[formatSpeed(d.speed_kbps), d.time_left && formatLeft(d.time_left)].filter(Boolean).join(' · ')}</p>
      )}
      {d.items.length > 0 && (
        <ul className="mt-2 space-y-1 text-sm text-gray-300">
          {d.items.slice(0, 3).map(i => <li key={i.id || `${i.source}-${i.source_id}`} className="truncate">{i.title}{i.detail ? ` · ${i.detail}` : ''}</li>)}
        </ul>
      )}
      {stuck > 0 && (
        <p className="mt-2 flex items-center gap-2 text-sm text-amber-300"><TriangleAlert size={15} className="shrink-0" aria-hidden="true" />{t('widgets.media.attention', { count: stuck })}</p>
      )}
      {o?.playing.map((p, i) => (
        <p key={i} className="mt-2 flex items-center gap-2 text-sm text-gray-300">
          <Play size={14} className="shrink-0 text-green-400" aria-hidden="true" />
          <span className="min-w-0 truncate">{[p.user, p.title].filter(Boolean).join(': ')}</span>
        </p>
      ))}
      <WidgetLink to="/media">{t('widgets.media.open')}</WidgetLink>
    </Widget>
  )
}
