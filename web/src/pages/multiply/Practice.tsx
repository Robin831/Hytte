import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Lightbulb } from 'lucide-react'
import {
  DRILLS, bestTechnique, diagnose, randomPair, stepsFor, techniqueOptions,
  type Level, type Pair, type Slip, type Step, type Technique,
} from './multiply'
import { slipText, techniqueName, techniqueRule } from './labels'
import { Working } from './Working'

const MASTER_SECONDS = 30

/** One pair to work out. On level 1 it is asked in parts: step 0 is which
 * shortcut fits, then one part per line of working. */
interface Round extends Pair {
  technique: Technique
  steps: Step[]
  options: Technique[]
}

interface Outcome {
  correct: boolean
  ms: number
  picked: Technique | null
  slip: Slip | 'timeout' | null
}

function newRound(level: Level, drill: Technique): Round {
  const { a, b } = randomPair(level, drill)
  const technique = bestTechnique(a, b)
  return { a, b, technique, steps: stepsFor(technique, a, b), options: techniqueOptions(a, b) }
}

async function record(body: Record<string, unknown>) {
  const res = await fetch('/api/math/multiply/attempts', {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  if (!res.ok) throw new Error(String(res.status))
}

export default function Practice({ onSaved }: { onSaved?: () => void }) {
  const { t } = useTranslation('multiply')
  const [level, setLevel] = useState<Level | null>(null)
  const [drill, setDrill] = useState<Technique>('round')
  const [round, setRound] = useState<Round | null>(null)
  const [step, setStep] = useState(0)
  const [input, setInput] = useState('')
  const [outcome, setOutcome] = useState<Outcome | null>(null)
  const [hintsShown, setHintsShown] = useState(0)
  const [elapsed, setElapsed] = useState(0)
  const [session, setSession] = useState({ correct: 0, total: 0, streak: 0 })
  const [saveFailed, setSaveFailed] = useState(false)
  const started = useRef(0)
  const answered = useRef(false) // set at once, so a question is never answered twice
  const helped = useRef(0) // hints taken and steps missed so far in this round

  const start = (lvl: Level) => {
    setLevel(lvl)
    setRound(newRound(lvl, drill))
    setStep(0)
    setInput('')
    setOutcome(null)
    setHintsShown(0)
    setElapsed(0)
    helped.current = 0
    answered.current = false
    started.current = performance.now()
  }

  const guided = level === 1
  const picking = guided && step === 0
  const lastStep = !!round && (!guided || step === round.steps.length)

  const finish = useCallback((answer: number | null, picked: Technique | null) => {
    if (!level || !round || answered.current) return
    answered.current = true
    const ms = Math.round(performance.now() - started.current)
    const target = guided && step > 0 ? round.steps[step - 1].value : round.a * round.b
    const correct = picked ? picked === round.technique : answer === target
    let slip: Outcome['slip'] = null
    if (!picked && answer === null) slip = 'timeout'
    else if (!correct && lastStep && answer !== null) slip = diagnose(round.a, round.b, answer)
    setOutcome({ correct, ms, picked, slip })
    helped.current += hintsShown
    if (!lastStep) {
      if (!correct) helped.current++
      return
    }
    setSession(s => ({ correct: s.correct + (correct ? 1 : 0), total: s.total + 1, streak: correct ? s.streak + 1 : 0 }))
    record({
      level, technique: round.technique, a: round.a, b: round.b, answer: answer ?? -1,
      response_ms: Math.min(ms, 3_600_000), hints: Math.min(helped.current, 20), slip: slip ?? '',
    }).then(() => { setSaveFailed(false); onSaved?.() }).catch(() => setSaveFailed(true))
  }, [guided, hintsShown, lastStep, level, onSaved, round, step])

  const next = () => {
    if (!level) return
    if (lastStep) {
      start(level)
      return
    }
    answered.current = false
    setStep(s => s + 1)
    setInput('')
    setOutcome(null)
    setHintsShown(0)
  }

  // Stopwatch / countdown.
  useEffect(() => {
    if (!round || outcome || (level !== 4 && level !== 5)) return
    const id = window.setInterval(() => {
      const secs = (performance.now() - started.current) / 1000
      setElapsed(secs)
      if (level === 5 && secs >= MASTER_SECONDS) finish(null, null)
    }, 200)
    return () => window.clearInterval(id)
  }, [finish, level, outcome, round])

  if (!level || !round) return <LevelPicker drill={drill} onDrill={setDrill} onPick={start} />

  const { a, b, technique, steps } = round
  const shownStep = guided && step > 0 ? steps[step - 1] : null
  const target = shownStep ? shownStep.value : a * b
  // Hints: the trick, then its working line by line, stopping short of the answer.
  const hints = picking ? []
    : guided ? [techniqueRule(t, technique)]
      : [`${techniqueName(t, technique)}: ${techniqueRule(t, technique)}`, ...steps.slice(0, -1).map(s => `${s.expr} = ${s.value}`)]

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-gray-400">
        <button type="button" onClick={() => { setLevel(null); setRound(null) }} className="underline hover:text-white cursor-pointer">{t('practice.changeLevel')}</button>
        <span>
          {t('practice.session', { correct: session.correct, total: session.total })} · {t('practice.streak', { count: session.streak })}
        </span>
      </div>
      {saveFailed && <p role="alert" className="text-sm text-red-300">{t('practice.saveError')}</p>}

      <div className="rounded-lg border border-gray-800 bg-gray-800/30 p-4 space-y-4">
        {guided && (
          <p className="text-xs text-gray-400">
            {t('practice.stepOf', { step: step + 1, total: steps.length + 1 })} · {a} × {b}{step > 0 && ` · ${techniqueName(t, technique)}`}
          </p>
        )}
        <div className="flex items-start justify-between gap-3">
          <h2 className={picking ? 'text-lg sm:text-xl font-semibold' : 'text-3xl sm:text-4xl font-bold tabular-nums'}>
            {picking ? t('practice.qTechnique', { a, b }) : shownStep ? shownStep.expr : `${a} × ${b}`}
          </h2>
          {(level === 4 || level === 5) && (
            <span className={`shrink-0 tabular-nums text-lg ${level === 5 && MASTER_SECONDS - elapsed < 10 ? 'text-red-400' : 'text-gray-300'}`}>
              {level === 5 ? Math.max(0, Math.ceil(MASTER_SECONDS - elapsed)) : Math.floor(elapsed)}s
            </span>
          )}
        </div>

        {picking ? (
          <div className="grid sm:grid-cols-2 gap-2">
            {round.options.map(o => {
              let style = 'bg-gray-800 border-gray-700 hover:border-blue-500'
              if (outcome && o === technique) style = 'bg-emerald-700 border-emerald-500'
              else if (outcome && o === outcome.picked) style = 'bg-red-800 border-red-600'
              return (
                <button key={o} type="button" disabled={!!outcome} onClick={() => finish(null, o)} className={`rounded-lg border px-3 py-3 text-left font-medium cursor-pointer disabled:cursor-default ${style}`}>
                  {techniqueName(t, o)}
                </button>
              )
            })}
          </div>
        ) : !outcome && (
          <form
            onSubmit={e => { e.preventDefault(); if (input) finish(Number(input), null) }}
            className="flex gap-2"
          >
            <input
              key={`${a}-${b}-${step}`}
              autoFocus
              inputMode="numeric"
              autoComplete="off"
              maxLength={6}
              aria-label={t('practice.answerLabel')}
              value={input}
              onChange={e => setInput(e.target.value.replace(/\D/g, ''))}
              className="w-36 bg-gray-900 border border-gray-700 rounded-lg px-3 py-2 text-2xl text-white tabular-nums focus:outline-none focus:border-blue-500"
            />
            <button type="submit" disabled={!input} className="px-4 py-2 rounded-lg bg-blue-600 hover:bg-blue-500 disabled:opacity-40 font-medium cursor-pointer disabled:cursor-default">
              {t('practice.submit')}
            </button>
          </form>
        )}

        {!outcome && (level === 5 ? <p className="text-xs text-gray-500">{t('practice.noHints')}</p> : (
          <div className="space-y-1">
            {hints.slice(0, hintsShown).map((h, i) => (
              <p key={i} className="text-sm text-amber-200 flex gap-2"><Lightbulb size={14} className="mt-0.5 shrink-0" aria-hidden="true" />{h}</p>
            ))}
            {hintsShown < hints.length && (
              <button type="button" onClick={() => setHintsShown(h => h + 1)} className="inline-flex items-center gap-1 text-xs text-amber-300 hover:text-amber-200 cursor-pointer">
                <Lightbulb size={12} aria-hidden="true" /> {t('practice.hint')}
              </button>
            )}
          </div>
        ))}

        {outcome && (
          <div className="space-y-3">
            <div role="status" className="space-y-1">
              <p className={`font-semibold ${outcome.correct ? 'text-emerald-300' : 'text-red-300'}`}>
                {outcome.correct
                  ? `${t('practice.correct')}${lastStep ? ` ${t('practice.time', { seconds: (outcome.ms / 1000).toFixed(1) })}` : ''}`
                  : outcome.slip === 'timeout'
                    ? t('practice.timeUp', { answer: target })
                    : t('practice.wrong', { answer: picking ? techniqueName(t, technique) : target })}
              </p>
              {!outcome.correct && !picking && outcome.slip !== 'timeout' && <p className="text-sm text-gray-400 tabular-nums"><s>{input}</s></p>}
              {outcome.slip && outcome.slip !== 'timeout' && <p className="text-sm text-amber-200">{slipText(t, outcome.slip)}</p>}
            </div>
            {picking && <p className="text-sm text-gray-300">{techniqueRule(t, technique)}</p>}
            {shownStep && !lastStep && <p className="text-sm text-gray-300 tabular-nums">{shownStep.expr} = {shownStep.value}</p>}
            {lastStep && <div className="rounded bg-gray-900 p-3"><Working a={a} b={b} /></div>}
            {/* A held Enter must not run past the working just shown. */}
            <button type="button" onClick={next} onKeyDown={e => { if (e.repeat) e.preventDefault() }} autoFocus className="px-4 py-2 rounded bg-blue-600 hover:bg-blue-500 text-sm font-medium cursor-pointer">
              {t('practice.next')} <span className="text-xs text-blue-200">({t('practice.nextKey')})</span>
            </button>
          </div>
        )}
      </div>
    </div>
  )
}

function LevelPicker({ drill, onDrill, onPick }: { drill: Technique; onDrill: (d: Technique) => void; onPick: (l: Level) => void }) {
  const { t } = useTranslation('multiply')
  const levels: { level: Level; title: string; blurb: string }[] = [
    { level: 1, title: t('practice.level1'), blurb: t('practice.level1Blurb') },
    { level: 2, title: t('practice.level2'), blurb: t('practice.level2Blurb') },
    { level: 3, title: t('practice.level3'), blurb: t('practice.level3Blurb') },
    { level: 4, title: t('practice.level4'), blurb: t('practice.level4Blurb') },
    { level: 5, title: t('practice.level5'), blurb: t('practice.level5Blurb', { seconds: MASTER_SECONDS }) },
  ]
  return (
    <div className="space-y-3">
      <h2 className="font-semibold">{t('practice.pickLevel')}</h2>
      <ul className="grid gap-2 sm:grid-cols-2">
        {levels.map(l => (
          <li key={l.level} className="rounded-lg border border-gray-700 bg-gray-800 p-3 space-y-2">
            <button type="button" onClick={() => onPick(l.level)} className="w-full text-left cursor-pointer">
              <p className="font-semibold"><span className="text-blue-400">{l.level}</span> · {l.title}</p>
              <p className="text-sm text-gray-400">{l.blurb}</p>
            </button>
            {l.level === 2 && (
              <div role="radiogroup" aria-label={t('practice.drillLabel')} className="flex flex-wrap gap-1.5">
                {DRILLS.map(d => (
                  <button
                    key={d}
                    type="button"
                    role="radio"
                    aria-checked={drill === d}
                    onClick={() => onDrill(d)}
                    className={`px-2.5 py-1 rounded-full text-xs border cursor-pointer ${drill === d ? 'bg-blue-700 border-blue-500' : 'bg-gray-900 border-gray-700 text-gray-300'}`}
                  >
                    {techniqueName(t, d)}
                  </button>
                ))}
              </div>
            )}
          </li>
        ))}
      </ul>
    </div>
  )
}
