import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { Slip, Technique } from './multiply'
import { slipText, techniqueName } from './labels'

interface Summary {
  level?: number
  technique?: Technique
  attempts: number
  correct: number
  accuracy: number
  median_ms: number
  best_ms: number
  streak: number
  best_streak: number
}

interface Attempt {
  level: number
  technique: Technique
  a: number
  b: number
  answer: number
  response_ms: number
  correct: boolean
}

interface StatsData {
  levels: Summary[]
  techniques: Summary[]
  slips: Partial<Record<Slip | 'timeout', number>>
  recent: Attempt[]
  today: { attempts: number; correct: number }
  daily: { day: string; attempts: number; correct: number }[]
}

const secs = (ms: number) => (ms > 0 ? `${(ms / 1000).toFixed(1)} s` : '—')

function SummaryTable({ heading, rows }: { heading: string; rows: { label: string; s: Summary }[] }) {
  const { t } = useTranslation('multiply')
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-sm">
        <thead>
          <tr className="text-left text-xs text-gray-400">
            <th className="font-normal py-1 pr-3">{heading}</th>
            <th className="font-normal py-1 pr-3">{t('stats.attempts')}</th>
            <th className="font-normal py-1 pr-3">{t('stats.accuracy')}</th>
            <th className="font-normal py-1 pr-3">{t('stats.median')}</th>
            <th className="font-normal py-1 pr-3">{t('stats.best')}</th>
            <th className="font-normal py-1 hidden sm:table-cell">{t('stats.streak')}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(({ label, s }) => (
            <tr key={label} className="border-t border-gray-800 tabular-nums">
              <td className="py-1.5 pr-3">{label}</td>
              <td className="py-1.5 pr-3">{s.attempts}</td>
              <td className="py-1.5 pr-3 whitespace-nowrap">{Math.round(s.accuracy * 100)} %</td>
              <td className="py-1.5 pr-3 whitespace-nowrap">{secs(s.median_ms)}</td>
              <td className="py-1.5 pr-3 whitespace-nowrap">{secs(s.best_ms)}</td>
              <td className="py-1.5 hidden sm:table-cell">{s.streak} ({s.best_streak})</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export default function Stats({ version }: { version: number }) {
  const { t } = useTranslation('multiply')
  const [data, setData] = useState<StatsData | null>(null)
  const [error, setError] = useState(false)

  useEffect(() => {
    const c = new AbortController()
    fetch('/api/math/multiply/stats', { credentials: 'include', signal: c.signal })
      .then(r => (r.ok ? r.json() : Promise.reject(new Error(String(r.status)))))
      .then((d: StatsData) => { setData(d); setError(false) })
      .catch(() => { if (!c.signal.aborted) setError(true) })
    return () => c.abort()
  }, [version])

  if (error) return <p role="alert" className="text-sm text-red-300">{t('errors.load')}</p>
  if (!data) return null
  if (data.levels.length === 0) return <p className="text-sm text-gray-400">{t('stats.empty')}</p>

  const slips = (Object.entries(data.slips) as [Slip | 'timeout', number][]).sort((x, y) => y[1] - x[1])
  const maxDaily = Math.max(1, ...data.daily.map(d => d.attempts))

  return (
    <div className="space-y-5">
      <p className="text-sm text-gray-300">{t('stats.todayLine', { correct: data.today.correct, attempts: data.today.attempts })}</p>
      <SummaryTable heading={t('stats.level')} rows={data.levels.map(s => ({ label: String(s.level), s }))} />

      {data.techniques.length > 0 && (
        <section>
          <h3 className="text-sm font-semibold mb-1">{t('stats.techniquesTitle')}</h3>
          <SummaryTable heading={t('stats.technique')} rows={data.techniques.map(s => ({ label: techniqueName(t, s.technique!), s }))} />
        </section>
      )}

      <section>
        <h3 className="text-sm font-semibold mb-1">{t('stats.slipsTitle')}</h3>
        {slips.length === 0 ? <p className="text-sm text-gray-400">{t('stats.noSlips')}</p> : (
          <ul className="space-y-1 text-sm">
            {slips.map(([s, n]) => (
              <li key={s} className="flex gap-2"><span className="tabular-nums text-amber-300 w-8 shrink-0">{n}×</span><span className="text-gray-300">{slipText(t, s)}</span></li>
            ))}
          </ul>
        )}
      </section>

      {data.daily.length > 0 && (
        <section>
          <h3 className="text-sm font-semibold mb-1">{t('stats.dailyTitle')}</h3>
          <div className="flex items-end gap-1 h-16">
            {data.daily.map(d => (
              <div key={d.day} title={`${d.day}: ${d.correct}/${d.attempts}`} className="flex-1 max-w-4 flex flex-col justify-end h-full">
                <div className="bg-red-800/70" style={{ height: `${((d.attempts - d.correct) / maxDaily) * 100}%` }} />
                <div className="bg-emerald-600" style={{ height: `${(d.correct / maxDaily) * 100}%` }} />
              </div>
            ))}
          </div>
        </section>
      )}

      <section>
        <h3 className="text-sm font-semibold mb-1">{t('stats.recentTitle')}</h3>
        <ul className="text-sm divide-y divide-gray-800">
          {data.recent.map((r, i) => (
            <li key={i} className="flex flex-wrap gap-x-3 py-1 tabular-nums">
              <span className={r.correct ? 'text-emerald-400' : 'text-red-400'}>{r.correct ? '✓' : '✗'}</span>
              <span className="text-gray-400">{r.level}</span>
              <span>{r.a} × {r.b} = {r.a * r.b}</span>
              {!r.correct && r.answer >= 0 && <s className="text-gray-500">{r.answer}</s>}
              <span className="text-gray-500">{secs(r.response_ms)}</span>
            </li>
          ))}
        </ul>
      </section>
    </div>
  )
}
