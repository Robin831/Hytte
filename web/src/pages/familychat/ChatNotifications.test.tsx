// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import ChatNotifications from './ChatNotifications'

const t = (k: string) => k
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t, i18n: { language: 'en' } }) }))
const push = vi.hoisted(() => ({ isPushSupported: vi.fn(), isPushSubscribed: vi.fn(), subscribeToPush: vi.fn() }))
vi.mock('../../push', () => push)

const notification = { permission: 'default', requestPermission: vi.fn() }

beforeEach(() => {
  localStorage.clear()
  notification.permission = 'default'
  notification.requestPermission.mockReset()
  push.isPushSupported.mockReturnValue(true)
  push.isPushSubscribed.mockResolvedValue(false)
  push.subscribeToPush.mockResolvedValue(true)
  vi.stubGlobal('Notification', notification)
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true }))
})
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

describe('ChatNotifications', () => {
  it('turns notifications on and sends a test message', async () => {
    notification.requestPermission.mockResolvedValue('granted')
    render(<ChatNotifications />)
    fireEvent.click(await screen.findByRole('button', { name: 'notifications.turnOn' }))
    expect(await screen.findByText('notifications.testSent')).toBeTruthy()
    expect(screen.getByText('notifications.onTitle')).toBeTruthy()
    const [url, init] = vi.mocked(fetch).mock.calls[0]
    expect(url).toBe('/api/push/test')
    expect(JSON.parse(String(init!.body)).url).toBe('/family-chat')
  })

  it('says so when the phone blocks them', async () => {
    notification.requestPermission.mockResolvedValue('denied')
    render(<ChatNotifications />)
    fireEvent.click(await screen.findByRole('button', { name: 'notifications.turnOn' }))
    expect(await screen.findByText('notifications.blockedHint')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'notifications.turnOn' })).toBeNull()
  })

  it('keeps a small reminder once closed', async () => {
    render(<ChatNotifications />)
    fireEvent.click(await screen.findByRole('button', { name: 'notifications.close' }))
    fireEvent.click(screen.getByRole('button', { name: 'notifications.offShort' }))
    expect(screen.getByText('notifications.offTitle')).toBeTruthy()
  })

  it('stays out of the way when they are on, and re-registers the phone', async () => {
    notification.permission = 'granted'
    push.isPushSubscribed.mockResolvedValue(true)
    push.subscribeToPush.mockClear()
    const { container } = render(<ChatNotifications />)
    await waitFor(() => expect(push.subscribeToPush).toHaveBeenCalled())
    expect(container.innerHTML).toBe('')
  })
})
