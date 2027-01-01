import { useTranslation } from 'react-i18next'
import { PhoneMissed } from 'lucide-react'
import type { CallKind } from './voice/useVoiceCall'

interface MissedCallProps {
  kind: CallKind
  /** The reader made this call themselves, and nobody answered. */
  isOwn: boolean
  callerLabel: string
  relative: string
  onCallBack?: (kind: CallKind) => void
}

/** The line a call nobody answered leaves in the conversation. */
export default function MissedCall({ kind, isOwn, callerLabel, relative, onCallBack }: MissedCallProps) {
  const { t } = useTranslation('familyChat')
  const tone = isOwn ? 'border-gray-700 bg-gray-800/60 text-gray-300' : 'border-red-700/50 bg-red-900/30 text-red-200'
  return (
    <div className="flex justify-center" data-testid="missed-call">
      <div className={`inline-flex max-w-full flex-wrap items-center justify-center gap-x-2 gap-y-1 rounded-2xl border px-3 py-2 text-xs ${tone}`}>
        <PhoneMissed size={14} className="shrink-0" aria-hidden="true" />
        <span>{isOwn ? t('call.noAnswer') : t('call.missedFrom', { name: callerLabel })}</span>
        {relative && <span className="opacity-70">{relative}</span>}
        {onCallBack && (
          <button
            type="button"
            onClick={() => onCallBack(kind)}
            className="cursor-pointer rounded-md bg-white/10 px-2.5 py-1 font-medium hover:bg-white/20"
          >
            {isOwn ? t('call.tryAgain') : t('call.callBack')}
          </button>
        )}
      </div>
    </div>
  )
}
