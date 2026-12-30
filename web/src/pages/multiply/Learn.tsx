import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { TRICKS, type Pair, type Technique } from './multiply'
import { techniqueName, techniqueRule } from './labels'
import { Steps, Working } from './Working'

const card = 'rounded-lg border border-gray-800 bg-gray-800/30 p-4 space-y-2'

const EXAMPLES: Record<Technique, Pair> = {
  eleven: { a: 63, b: 11 },
  tens: { a: 43, b: 47 },
  square: { a: 38, b: 38 },
  hundred: { a: 96, b: 93 },
  teens: { a: 13, b: 16 },
  halve: { a: 35, b: 18 },
  squares: { a: 47, b: 53 },
  round: { a: 49, b: 37 },
  split: { a: 47, b: 36 },
  cross: { a: 47, b: 36 },
}

function TechniqueCard({ technique }: { technique: Technique }) {
  const { t } = useTranslation('multiply')
  const { a, b } = EXAMPLES[technique]
  return (
    <section className={card}>
      <h3 className="font-semibold">{techniqueName(t, technique)}</h3>
      <p className="text-sm text-gray-300">{techniqueRule(t, technique)}</p>
      <div className="rounded bg-gray-900 p-3">
        <p className="text-sm text-blue-300 font-medium tabular-nums mb-1">{a} × {b}</p>
        <Steps a={a} b={b} technique={technique} />
      </div>
    </section>
  )
}

const parse = (s: string): number | null => (/^[1-9]\d$/.test(s.trim()) ? Number(s) : null)

export default function Learn() {
  const { t } = useTranslation('multiply')
  const [first, setFirst] = useState('47')
  const [second, setSecond] = useState('53')
  const a = parse(first)
  const b = parse(second)
  const input = 'w-20 bg-gray-800 border border-gray-700 rounded px-2 py-1.5 text-base text-white tabular-nums'

  return (
    <div className="space-y-5">
      <p className="text-sm text-gray-300">{t('learn.intro')}</p>

      <section className={card}>
        <h2 className="font-semibold">{t('learn.tryTitle')}</h2>
        <div className="flex items-center gap-2">
          <input inputMode="numeric" maxLength={2} aria-label={t('learn.tryFirst')} value={first} onChange={e => setFirst(e.target.value)} className={input} />
          <span aria-hidden="true">×</span>
          <input inputMode="numeric" maxLength={2} aria-label={t('learn.trySecond')} value={second} onChange={e => setSecond(e.target.value)} className={input} />
        </div>
        {a !== null && b !== null ? <Working a={a} b={b} /> : <p className="text-sm text-amber-300">{t('learn.tryInvalid')}</p>}
      </section>

      <div className="space-y-3">
        <h2 className="text-lg font-semibold">{t('learn.tricksTitle')}</h2>
        <div className="grid gap-3 sm:grid-cols-2">
          {TRICKS.map(tech => <TechniqueCard key={tech} technique={tech} />)}
        </div>
      </div>

      <div className="space-y-3">
        <h2 className="text-lg font-semibold">{t('learn.alwaysTitle')}</h2>
        <p className="text-sm text-gray-300">{t('learn.alwaysBody')}</p>
        <div className="grid gap-3 sm:grid-cols-2">
          <TechniqueCard technique="split" />
          <TechniqueCard technique="cross" />
        </div>
      </div>

      <section className="rounded-lg border border-amber-700/50 bg-amber-900/10 p-4 space-y-2">
        <h2 className="font-semibold text-amber-200">{t('learn.checkTitle')}</h2>
        <p className="text-sm">{t('learn.checkOnes')}</p>
        <p className="text-sm">{t('learn.checkNines')}</p>
      </section>
    </div>
  )
}
