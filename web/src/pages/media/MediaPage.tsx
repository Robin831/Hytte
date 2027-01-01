import { useTranslation } from 'react-i18next'
import { useSearchParams } from 'react-router'
import { Clapperboard } from 'lucide-react'
import FindTab from './FindTab'
import MissingTab from './MissingTab'
import NowTab from './NowTab'
import SettingsTab from './SettingsTab'
import WatchedTab from './WatchedTab'

const TABS = ['now', 'find', 'missing', 'watched', 'settings'] as const
type Tab = (typeof TABS)[number]

/** The media server in one place: Sonarr, Radarr, SABnzbd and Plex. */
export default function MediaPage() {
  const { t } = useTranslation('media')
  const [params, setParams] = useSearchParams()
  const tab = TABS.find(k => k === params.get('tab')) ?? 'now'
  const go = (k: Tab) => setParams(k === 'now' ? {} : { tab: k }, { replace: true })
  const label = (k: Tab) => {
    switch (k) {
      case 'find': return t('tabs.find')
      case 'missing': return t('tabs.missing')
      case 'watched': return t('tabs.watched')
      case 'settings': return t('tabs.settings')
      default: return t('tabs.now')
    }
  }
  return (
    <div className="mx-auto max-w-6xl space-y-4 p-4 sm:p-6">
      <h1 className="flex items-center gap-3 text-2xl font-bold"><Clapperboard size={26} className="text-blue-400" aria-hidden="true" />{t('title')}</h1>
      <div role="tablist" aria-label={t('title')} className="flex gap-1 overflow-x-auto border-b border-gray-800">
        {TABS.map(k => (
          <button
            key={k}
            role="tab"
            type="button"
            aria-selected={tab === k}
            onClick={() => go(k)}
            className={`cursor-pointer whitespace-nowrap border-b-2 px-3 py-2 text-sm ${tab === k ? 'border-blue-400 text-white' : 'border-transparent text-gray-400 hover:text-white'}`}
          >
            {label(k)}
          </button>
        ))}
      </div>
      {tab === 'now' && <NowTab onSetUp={() => go('settings')} />}
      {tab === 'find' && <FindTab />}
      {tab === 'missing' && <MissingTab />}
      {tab === 'watched' && <WatchedTab />}
      {tab === 'settings' && <SettingsTab />}
    </div>
  )
}
