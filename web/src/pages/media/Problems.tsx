import { useTranslation } from 'react-i18next'
import { TriangleAlert } from 'lucide-react'
import { SERVICES, SERVICE_LABEL, type Problems as ProblemMap } from './api'
import { problemText } from './format'

/** Apps that are set up but not answering; the rest of the page still works. */
export default function Problems({ problems }: { problems: ProblemMap }) {
  const { t } = useTranslation('media')
  const list = SERVICES.flatMap(s => {
    const p = problems[s]
    return p && p.code !== 'not_configured' ? [{ s, p }] : []
  })
  if (list.length === 0) return null
  return (
    <ul className="space-y-1 rounded-lg border border-amber-800 bg-amber-950/40 p-3 text-sm text-amber-100">
      {list.map(({ s, p }) => (
        <li key={s} className="flex gap-2">
          <TriangleAlert size={16} className="mt-0.5 shrink-0 text-amber-400" aria-hidden="true" />
          <span className="min-w-0 break-words"><strong>{SERVICE_LABEL[s]}:</strong> {problemText(p, t)}</span>
        </li>
      ))}
    </ul>
  )
}
