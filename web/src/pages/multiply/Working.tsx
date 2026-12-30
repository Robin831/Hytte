import { useTranslation } from 'react-i18next'
import { stepsFor, techniquesFor, type Technique } from './multiply'
import { techniqueName, techniqueRule } from './labels'

/** A technique's working for a pair, one line per step. */
export function Steps({ a, b, technique }: { a: number; b: number; technique: Technique }) {
  const steps = stepsFor(technique, a, b)
  return (
    <ol className="space-y-0.5 text-sm tabular-nums">
      {steps.map((s, i) => (
        <li key={i} className={i === steps.length - 1 ? 'font-semibold text-white' : 'text-gray-300'}>{s.expr} = {s.value}</li>
      ))}
    </ol>
  )
}

/** The easiest way to work out a pair, with the other ways folded away. */
export function Working({ a, b }: { a: number; b: number }) {
  const { t } = useTranslation('multiply')
  const [best, ...others] = techniquesFor(a, b)
  return (
    <div className="space-y-2">
      <p className="text-sm font-semibold text-blue-300">{t('practice.easiest', { technique: techniqueName(t, best) })}</p>
      <p className="text-sm text-gray-400">{techniqueRule(t, best)}</p>
      <Steps a={a} b={b} technique={best} />
      <details className="text-sm">
        <summary className="cursor-pointer text-gray-400 hover:text-white">{t('learn.tryOther')}</summary>
        <div className="grid gap-3 sm:grid-cols-2 pt-2">
          {others.map(tech => (
            <div key={tech}>
              <p className="text-gray-300 font-medium">{techniqueName(t, tech)}</p>
              <Steps a={a} b={b} technique={tech} />
            </div>
          ))}
        </div>
      </details>
    </div>
  )
}
