// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import SocksPage from './SocksPage'
import type { Socks } from './api'

function mockT(key: string, opts?: Record<string, unknown>): string {
  return opts ? `${key}:${Object.values(opts).join(',')}` : key
}
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: mockT, i18n: { language: 'en' } }),
  initReactI18next: { type: '3rdParty', init: () => {} },
}))
vi.mock('../../i18n', () => ({ default: { language: 'en' } }))

let state: Socks
let sent: { path: string; body: unknown }[]
const sock = (id: number, extra = {}) => ({ id, description: `sock ${id}`, since: '2026-12-30T10:00:00Z', box: { x0: 0.1, y0: 0.1, x1: 0.2, y1: 0.4 }, ...extra })

beforeEach(() => {
  sent = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    if (init?.method && init.method !== 'GET') {
      sent.push({ path: `${init.method} ${url.replace('/api/socks', '')}`, body: init.body ? JSON.parse(String(init.body)) : undefined })
      return new Response(null, { status: 204 })
    }
    return new Response(JSON.stringify(state))
  }))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('socks page', () => {
  it('asks about every suggestion before the rest starts waiting', async () => {
    state = {
      photo: { id: 7, state: 'review', socks: [sock(1, { partner_id: 50, sure: true }), sock(2, { partner_id: 51 }), sock(3, { partner_id: 4 }), sock(4), sock(5), sock(6), sock(8, { partner_id: 999 }), sock(9, { partner_id: 52 })] },
      waiting: [sock(50), sock(51), sock(52)],
      pairs: 3,
    }
    render(<SocksPage />)
    expect(await screen.findByText('found:4')).toBeTruthy()
    const answer = (n: number, a: string) => fireEvent.click(within(screen.getByRole('group', { name: `match:${n}` })).getByRole('button', { name: a }))
    // 5, 6 and 8 (whose partner is gone) have none.
    expect(screen.getByText('singles:3')).toBeTruthy()
    expect((screen.getByRole('button', { name: 'answer:4' }) as HTMLButtonElement).disabled).toBe(true)
    answer(1, 'isPair')
    answer(2, 'notPair')
    answer(3, 'isPair')
    answer(4, 'same')
    fireEvent.click(screen.getAllByRole('button', { name: 'sock 6' })[0])
    fireEvent.click(screen.getByRole('button', { name: 'finishWait:3' }))
    await waitFor(() => expect(sent).toEqual([{ path: 'POST /photos/7/settle', body: { pairs: [[1, 50], [3, 4]], left_out: [6, 9] } }]))
  })

  it('pairs two waiting socks by hand and asks before removing', async () => {
    state = { photo: null, waiting: [sock(50), sock(51), sock(52, { since: '2020-01-01T00:00:00Z' })], pairs: 0 }
    render(<SocksPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'sock 50' }))
    expect(screen.queryByRole('button', { name: 'pairThese' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'sock 51' }))
    fireEvent.click(screen.getByRole('button', { name: 'pairThese' }))
    await waitFor(() => expect(sent).toEqual([{ path: 'POST /pair', body: { ids: [50, 51] } }]))
    fireEvent.click(screen.getByRole('button', { name: 'selectOld' }))
    fireEvent.click(screen.getByRole('button', { name: 'remove' }))
    expect(sent).toHaveLength(1)
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'remove' }))
    await waitFor(() => expect(sent[1]).toEqual({ path: 'POST /remove', body: { ids: [52] } }))
  })

  it('offers another try when the photo could not be read', async () => {
    state = { photo: { id: 7, state: 'failed', socks: [] }, waiting: [], pairs: 0 }
    render(<SocksPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'retry' }))
    await waitFor(() => expect(sent[0].path).toBe('POST /photos/7/retry'))
  })
})
