// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import MediaPage from './MediaPage'
import { dayOf, formatLeft, formatSize } from './format'

function mockT(key: string, opts?: Record<string, unknown>): string {
  return opts ? `${key}:${Object.values(opts).join(',')}` : key
}
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: mockT, i18n: { language: 'en' } }),
  initReactI18next: { type: '3rdParty', init: () => {} },
}))
vi.mock('../../i18n', () => ({ default: { language: 'en' } }))

type Reply = { status?: number; body?: unknown }
let replies: Record<string, Reply>
let sent: { path: string; method: string; body: unknown }[]

beforeEach(() => {
  sent = []
  replies = {
    'GET overview': { body: { upcoming: [], disks: [], playing: [], problems: {} } },
    'GET downloads': { body: { paused: false, speed_kbps: 2048, left_mb: 10, items: [], failed: [], problems: {} } },
    'POST downloads': { status: 204 },
  }
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    const path = url.replace('/api/media/', '')
    const method = init?.method ?? 'GET'
    if (method !== 'GET') sent.push({ path, method, body: init?.body ? JSON.parse(String(init.body)) : undefined })
    const r = replies[`${method} ${path}`] ?? { status: 404, body: { error: 'missing stub' } }
    return new Response(r.body === undefined ? null : JSON.stringify(r.body), { status: r.status ?? 200 })
  }))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  localStorage.clear()
})

const open = (tab = '') => render(<MemoryRouter initialEntries={[`/media${tab && `?tab=${tab}`}`]}><MediaPage /></MemoryRouter>)
const show = { id: 'SABnzbd_nzo_a', source: 'sonarr', source_id: 11, title: 'The Show', size_mb: 100, left_mb: 25, state: 'downloading' }

describe('media page', () => {
  it('points to the settings while nothing is set up', async () => {
    const none = { code: 'not_configured' }
    replies['GET downloads'] = { body: { items: [], failed: [], problems: { sonarr: none, radarr: none, sabnzbd: none, plex: none } } }
    replies['GET settings'] = { body: { services: [], username: '', has_password: false } }
    open()
    fireEvent.click(await screen.findByRole('button', { name: 'setUp.button' }))
    expect(await screen.findByText('settings.loginTitle')).toBeTruthy()
  })

  it('asks before removing, and can look for another version', async () => {
    replies['GET downloads'] = { body: { paused: false, speed_kbps: 0, left_mb: 25, items: [show], failed: [], problems: {} } }
    open()
    fireEvent.click(await screen.findByRole('button', { name: 'actions.more:The Show' }))
    fireEvent.click(screen.getByRole('button', { name: 'actions.remove' }))
    expect(sent).toEqual([])
    fireEvent.click(screen.getByRole('button', { name: 'remove.another' }))
    await waitFor(() => expect(sent).toHaveLength(1))
    expect(sent[0].body).toEqual({ action: 'remove', id: 'SABnzbd_nzo_a', source: 'sonarr', source_id: 11, another: true })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('removes a failed download nobody else knows from the history', async () => {
    replies['GET downloads'] = { body: { paused: false, speed_kbps: 0, left_mb: 0, items: [], failed: [{ id: 'SABnzbd_nzo_e', title: 'Bad', size_mb: 1, left_mb: 0, state: 'failed', problem: 'Unpacking failed' }], problems: {} } }
    open()
    fireEvent.click(await screen.findByRole('button', { name: 'actions.removeOne:Bad' }))
    expect(screen.queryByRole('button', { name: 'remove.another' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'remove.confirm' }))
    await waitFor(() => expect(sent[0]?.body).toEqual({ action: 'remove_failed', id: 'SABnzbd_nzo_e' }))
  })

  it('keeps the rest of the page when one app is down', async () => {
    replies['GET downloads'] = { body: { paused: false, speed_kbps: 0, left_mb: 25, items: [show], failed: [], problems: { radarr: { code: 'wrong_key' } } } }
    open()
    expect(await screen.findByText('problem.wrongKey')).toBeTruthy()
    expect(screen.getByText('The Show')).toBeTruthy()
  })

  it('searches, adds, and marks it as owned', async () => {
    replies['GET search?kind=series&q=show'] = { body: { results: [{ external_id: 77, title: 'The Show', year: 2020, in_library: false }] } }
    replies['GET options?kind=series'] = { body: { profiles: [{ id: 4, name: 'HD' }, { id: 5, name: 'UHD' }], folders: ['/tv'] } }
    replies['POST add'] = { body: { ok: true } }
    open('find')
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'show' } })
    fireEvent.submit(screen.getByRole('searchbox').closest('form')!)
    fireEvent.click(await screen.findByRole('button', { name: 'find.addOne:The Show' }))
    fireEvent.change(await screen.findByLabelText('add.quality'), { target: { value: '5' } })
    fireEvent.click(screen.getByRole('button', { name: 'add.button' }))
    expect(await screen.findByText('find.have')).toBeTruthy()
    expect(sent[0].body).toEqual({ kind: 'series', external_id: 77, profile_id: 5, folder: '/tv', monitor: 'all' })
  })

  it('lists who watched what, per person and further back', async () => {
    const entry = (person: string, title: string, at: string) => ({ account_id: person === 'Anna' ? 1 : 2, person, kind: 'movie', title, at })
    const people = [{ id: 1, name: 'Anna' }, { id: 2, name: 'Lise' }]
    replies['GET watched?offset=0'] = { body: { entries: [entry('Anna', 'Flow', '2026-12-30T20:00:00Z')], people, more: true, problems: {} } }
    replies['GET watched?offset=1'] = { body: { entries: [entry('Lise', 'Up', '2026-12-29T20:00:00Z')], people, more: false, problems: {} } }
    replies['GET watched?offset=0&account=2'] = { body: { entries: [entry('Lise', 'Up', '2026-12-29T20:00:00Z')], people, more: false, problems: {} } }
    replies['GET progress'] = { body: { next: [], series: [{ title: 'Older', seen: 12, episodes: 20 }], problems: {} } }
    open('watched')
    expect(await screen.findByText('watched.seen:12,20')).toBeTruthy()
    fireEvent.click(await screen.findByRole('button', { name: 'watched.more' }))
    expect(await screen.findByText('Up')).toBeTruthy()
    expect(screen.getByText('Flow')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Lise' }))
    await waitFor(() => expect(screen.queryByText('Flow')).toBeNull())
    expect(screen.getByText('Up')).toBeTruthy()
  })

  it('tests the connection right after saving and explains the outcome', async () => {
    replies['GET settings'] = { body: { services: [{ service: 'sonarr', url: '', has_key: false }], username: '', has_password: false } }
    replies['PUT settings/sonarr'] = { status: 204 }
    replies['POST settings/sonarr/test'] = { body: { ok: false, problem: { code: 'front_login' } } }
    open('settings')
    fireEvent.change((await screen.findAllByLabelText('settings.address'))[0], { target: { value: 'https://a.example' } })
    fireEvent.change(screen.getAllByLabelText(/^settings\.key/)[0], { target: { value: 'k' } })
    fireEvent.click(screen.getAllByRole('button', { name: 'settings.saveAndTest' })[0])
    expect(await screen.findByText('problem.frontLogin')).toBeTruthy()
    expect(sent[0]).toEqual({ path: 'settings/sonarr', method: 'PUT', body: { url: 'https://a.example', key: 'k' } })
  })
})

describe('formatting', () => {
  it('reads sizes, times and dates', () => {
    expect(formatSize(500)).toBe('500 MB')
    expect(formatSize(1536)).toBe('1.5 GB')
    expect(formatLeft('0:00:20')).toBe('1m')
    expect(formatLeft('02:05:00')).toBe('2h 5m')
    expect(formatLeft('1.03:00:00')).toBe('1d 3h')
    expect(formatLeft('1:03:00:00')).toBe('1d 3h')
    expect(dayOf('2027-01-05T00:00:00Z')).toBe('2027-01-05')
  })
})
