import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, X } from 'lucide-react'
import { formatDate } from '../../utils/formatDate'
import { photoPicture, sockPicture, type Box, type Photo, type Sock } from './api'

type Answer = 'pair' | 'no' | 'same'
interface Match { number: number; color: string; sock: Sock; partner: Sock; twin: boolean }

// Told apart by number as well, since colours repeat after eight.
const COLORS = ['#facc15', '#4ade80', '#60a5fa', '#f472b6', '#fb923c', '#a78bfa', '#2dd4bf', '#f87171']

function findMatches(photo: Photo, waiting: Sock[]): Match[] {
  const out: Match[] = []
  for (const sock of photo.socks) {
    if (!sock.partner_id) continue
    const twin = photo.socks.find(s => s.id === sock.partner_id)
    const partner = twin ?? waiting.find(s => s.id === sock.partner_id)
    if (!partner) continue
    out.push({ number: 0, color: '', sock, partner, twin: !!twin })
  }
  // The certain ones first; they are quickly answered.
  out.sort((a, b) => Number(!!b.sock.sure) - Number(!!a.sock.sure))
  return out.map((m, i) => ({ ...m, number: i + 1, color: COLORS[i % COLORS.length] }))
}

/** The photo with everything but the likely partners dimmed. */
function Overlay({ photo, matches }: { photo: Photo; matches: Match[] }) {
  const { t } = useTranslation('socks')
  const marks = matches.flatMap(m => [m.sock, ...(m.twin ? [m.partner] : [])].flatMap(s => (s.box ? [{ m, box: s.box, id: s.id }] : [])))
  const pct = (b: Box) => ({ left: `${b.x0 * 100}%`, top: `${b.y0 * 100}%`, width: `${(b.x1 - b.x0) * 100}%`, height: `${(b.y1 - b.y0) * 100}%` })
  return (
    <div className="relative overflow-hidden rounded-xl">
      <img src={photoPicture(photo.id)} alt={t('photo')} className="block w-full" />
      {marks.length > 0 && (
        <svg viewBox="0 0 1 1" preserveAspectRatio="none" className="absolute inset-0 h-full w-full" aria-hidden="true">
          <path
            fillRule="evenodd"
            fill="rgba(3,7,18,0.72)"
            d={`M0 0H1V1H0Z ${marks.map(({ box: b }) => `M${b.x0} ${b.y0}H${b.x1}V${b.y1}H${b.x0}Z`).join(' ')}`}
          />
        </svg>
      )}
      {marks.map(({ m, box, id }) => (
        <div key={id} className="absolute rounded border-2" style={{ ...pct(box), borderColor: m.color }}>
          <span className="absolute -left-0.5 -top-0.5 rounded-br px-1 text-xs font-bold text-gray-950" style={{ background: m.color }}>{m.number}</span>
        </div>
      ))}
    </div>
  )
}

function Picture({ sock, caption }: { sock: Sock; caption: string }) {
  return (
    <figure className="min-w-0 flex-1">
      <img src={sockPicture(sock.id)} alt={sock.description} className="h-48 w-full rounded-lg bg-gray-900 object-contain" />
      <figcaption className="mt-1 text-center text-xs text-gray-400">{caption}</figcaption>
    </figure>
  )
}

export default function Review({ photo, waiting, busy, onSettle, onDrop }: {
  photo: Photo; waiting: Sock[]; busy: boolean
  onSettle: (pairs: [number, number][], leftOut: number[]) => void; onDrop: () => void
}) {
  const { t } = useTranslation('socks')
  const [answers, setAnswers] = useState<Record<number, Answer>>({})
  const [leftOut, setLeftOut] = useState<number[]>([])

  const matches = findMatches(photo, waiting)
  const inMatch = new Set(matches.flatMap(m => [m.sock.id, m.partner.id]))
  const singles = photo.socks.filter(s => !inMatch.has(s.id))
  const open = matches.filter(m => !answers[m.sock.id]).length
  const declined = matches.filter(m => answers[m.sock.id] === 'no')
  const willWait = singles.length - leftOut.length + declined.reduce((n, m) => n + (m.twin ? 2 : 1), 0)

  const finish = () => onSettle(
    matches.filter(m => answers[m.sock.id] === 'pair').map(m => [m.sock.id, m.partner.id]),
    [...leftOut, ...matches.filter(m => answers[m.sock.id] === 'same').map(m => m.sock.id)],
  )
  const choice = (m: Match, a: Answer, label: string) => {
    const on = answers[m.sock.id] === a
    const color = !on ? 'bg-gray-700 text-gray-200 hover:bg-gray-600' : a === 'pair' ? 'bg-green-700 text-white' : 'bg-blue-700 text-white'
    return (
      <button type="button" aria-pressed={on} onClick={() => setAnswers(all => ({ ...all, [m.sock.id]: a }))} className={`flex-1 cursor-pointer rounded-lg px-2 py-2 text-sm ${color}`}>
        {label}
      </button>
    )
  }

  return (
    <section className="space-y-4">
      <div>
        <h2 className="text-lg font-semibold text-white">{matches.length > 0 ? t('found', { count: matches.length }) : t('none')}</h2>
        {matches.length === 0 && <p className="text-sm text-gray-400">{t('noneHint')}</p>}
      </div>
      <Overlay photo={photo} matches={matches} />

      {matches.length > 0 && (
        <>
          <ul className="grid grid-cols-1 gap-3 md:grid-cols-2">
            {matches.map(m => (
              <li key={m.sock.id} role="group" aria-label={t('match', { number: m.number })} className="rounded-xl bg-gray-800 p-3">
                <p className="mb-2 flex items-center gap-2 text-sm">
                  <span className="rounded px-1.5 font-bold text-gray-950" style={{ background: m.color }}>{m.number}</span>
                  <span className={m.sock.sure ? 'text-green-300' : 'text-amber-300'}>{m.sock.sure ? t('sure') : t('maybe')}</span>
                </p>
                <div className="flex gap-2">
                  <Picture sock={m.sock} caption={t('new')} />
                  <Picture sock={m.partner} caption={m.twin ? t('twin') : t('since', { date: formatDate(m.partner.since, { day: 'numeric', month: 'short' }) })} />
                </div>
                <div className="mt-3 flex gap-2">
                  {choice(m, 'pair', t('isPair'))}
                  {choice(m, 'no', t('notPair'))}
                  {!m.twin && choice(m, 'same', t('same'))}
                </div>
              </li>
            ))}
          </ul>
          {matches.some(m => !m.twin) && <p className="text-xs text-gray-500">{t('sameHint')}</p>}
        </>
      )}

      {singles.length > 0 && (
        <div>
          <h3 className="text-sm font-medium text-white">{t('singles', { count: singles.length })}</h3>
          <p className="text-xs text-gray-500">{t('singlesHint')}</p>
          <ul className="mt-2 grid grid-cols-5 gap-2 sm:grid-cols-8 lg:grid-cols-11">
            {singles.map(s => {
              const out = leftOut.includes(s.id)
              return (
                <li key={s.id}>
                  <button
                    type="button"
                    aria-pressed={out}
                    aria-label={`${s.description}${out ? ` (${t('leftOut')})` : ''}`}
                    onClick={() => setLeftOut(l => (out ? l.filter(id => id !== s.id) : [...l, s.id]))}
                    className="relative block w-full cursor-pointer"
                  >
                    <img src={sockPicture(s.id)} alt="" className={`h-24 w-full rounded-lg bg-gray-900 object-cover ${out ? 'opacity-25' : ''}`} />
                    {out && <X size={22} className="absolute inset-0 m-auto text-red-300" aria-hidden="true" />}
                  </button>
                </li>
              )
            })}
          </ul>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-3">
        <button type="button" disabled={busy || open > 0} onClick={finish} className="inline-flex cursor-pointer items-center gap-2 rounded-lg bg-blue-600 px-4 py-2 text-sm font-medium text-white hover:bg-blue-500 disabled:opacity-50">
          <Check size={16} aria-hidden="true" />
          {open > 0 ? t('answer', { count: open }) : willWait > 0 ? t('finishWait', { count: willWait }) : t('finish')}
        </button>
        <button type="button" disabled={busy} onClick={onDrop} className="cursor-pointer px-2 py-2 text-sm text-gray-400 hover:text-white">{t('drop')}</button>
      </div>
    </section>
  )
}
