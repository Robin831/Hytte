import type { TFunction } from 'i18next'
import { formatDate, formatNumber, formatTime, toLocalDateString } from '../../utils/formatDate'
import { MediaError, type Problem } from './api'

export function formatSize(mb: number): string {
  if (mb >= 1024 * 1024) return `${formatNumber(mb / 1024 / 1024, { maximumFractionDigits: 1 })} TB`
  if (mb >= 1024) return `${formatNumber(mb / 1024, { maximumFractionDigits: 1 })} GB`
  return `${formatNumber(Math.round(mb))} MB`
}

export const formatSpeed = (kbps: number) => `${formatNumber(kbps / 1024, { maximumFractionDigits: 1 })} MB/s`

/** "0:10:05" or "1.02:03:04" from the apps, without needless zeros. */
export function formatLeft(raw: string): string {
  const m = /^(?:(\d+)[.:](?=\d+:\d+:\d+))?(\d+):(\d+):(\d+)/.exec(raw)
  if (!m) return raw
  const [d, h, min] = [Number(m[1] ?? 0), Number(m[2]), Number(m[3])]
  const unit = (n: number, u: string) => formatNumber(n, { style: 'unit', unit: u, unitDisplay: 'narrow' })
  if (d > 0) return `${unit(d, 'day')} ${unit(h, 'hour')}`
  if (h > 0) return `${unit(h, 'hour')} ${unit(min, 'minute')}`
  return unit(Math.max(1, min), 'minute')
}

/** Calendar day in local time; films have a date only, which must not slip a day. */
export function dayOf(date: string): string {
  return /T00:00:00Z?$/.test(date) ? date.slice(0, 10) : toLocalDateString(new Date(date))
}

export function dayLabel(day: string, t: TFunction<'media'>): string {
  const diff = Math.round((Date.parse(day) - Date.parse(toLocalDateString())) / 86_400_000)
  if (diff === 0) return t('day.today')
  if (diff === 1) return t('day.tomorrow')
  if (diff === -1) return t('day.yesterday')
  return formatDate(`${day}T12:00:00`, { weekday: 'long', day: 'numeric', month: 'short' })
}

export const clock = (date: string) => formatTime(date, { hour: '2-digit', minute: '2-digit' })

/** What went wrong, and what to do about it. */
export function problemText(p: Problem, t: TFunction<'media'>): string {
  const detail = p.detail ?? ''
  switch (p.code) {
    case 'not_configured': return t('problem.notConfigured')
    case 'unreachable': return t('problem.unreachable', { detail })
    case 'front_login': return t('problem.frontLogin')
    case 'login_page': return t('problem.loginPage', { detail })
    case 'wrong_key': return t('problem.wrongKey')
    case 'moved': return t('problem.moved', { detail })
    case 'not_found': return t('problem.notFound')
    case 'rejected': return t('problem.rejected', { detail })
    default: return t('problem.unexpected')
  }
}

export function errorText(err: unknown, t: TFunction<'media'>): string {
  if (err instanceof MediaError) return err.problem ? problemText(err.problem, t) : err.message
  return t('problem.offline')
}
