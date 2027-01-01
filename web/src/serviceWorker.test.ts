import { beforeEach, describe, expect, it, vi } from 'vitest'
import source from '../public/sw.js?raw'

// Runs public/sw.js as the browser does, against stand-ins for its globals.
const origin = 'https://hytte.example'

type Handler = (event: Record<string, unknown>) => void
const client = (path: string, visibilityState = 'visible') => {
  const c = { url: origin + path, visibilityState, postMessage: vi.fn(), focus: vi.fn(), navigate: vi.fn() }
  c.navigate.mockResolvedValue(c)
  return c
}

let handlers: Record<string, Handler>
let windows: ReturnType<typeof client>[]
const showNotification = vi.fn()
const openWindow = vi.fn()

async function fire(type: string, event: Record<string, unknown>) {
  let done: unknown
  handlers[type]({ ...event, waitUntil: (p: unknown) => { done = p } })
  await done
}
const push = (data: unknown) => fire('push', { data: { json: () => data, text: () => '' } })
const click = (url: string) => fire('notificationclick', { notification: { close: vi.fn(), data: { url } } })

beforeEach(() => {
  handlers = {}
  windows = []
  showNotification.mockReset()
  openWindow.mockReset()
  const self = {
    location: { origin },
    addEventListener: (type: string, h: Handler) => { handlers[type] = h },
    registration: { showNotification },
    clients: { matchAll: async () => windows, openWindow },
  }
  new Function('self', source)(self)
})

describe('push', () => {
  it('lets a call ring until somebody reacts', async () => {
    await push({ title: 'Anna', body: 'Incoming call', url: '/family-chat/3?call=x', tag: 'c', type: 'call', actions: [{ action: 'answer', title: 'Answer' }] })
    const [title, options] = showNotification.mock.calls[0]
    expect(title).toBe('Anna')
    expect(options).toMatchObject({ requireInteraction: true, renotify: true, icon: '/chat-icon-192.png' })
    expect(options.actions).toHaveLength(1)
    expect(options.vibrate.length).toBeGreaterThan(2)
  })

  it('stays quiet only while that conversation is on screen', async () => {
    windows = [client('/family-chat/3')]
    await push({ title: 'Anna', url: '/family-chat/3' })
    expect(showNotification).not.toHaveBeenCalled()
    expect(windows[0].postMessage).toHaveBeenCalledWith({ type: 'chat-activity' })

    windows = [client('/family-chat/3', 'hidden'), client('/family-chat'), client('/family-chat/33')]
    await push({ title: 'Anna', url: '/family-chat/3' })
    expect(showNotification).toHaveBeenCalledTimes(1)
  })

  it('shows other notifications as before', async () => {
    windows = [client('/training')]
    await push({ title: 'Stride', body: 'x', url: '/training' })
    const options = showNotification.mock.calls[0][1]
    expect(options).toMatchObject({ icon: '/icon-192.png', renotify: false, requireInteraction: false })
  })
})

describe('click', () => {
  it('hands a chat link to an open chat, and never to another page', async () => {
    windows = [client('/training'), client('/family-chat', 'hidden')]
    await click('/family-chat/3')
    expect(windows[1].postMessage).toHaveBeenCalledWith({ type: 'chat-open', url: origin + '/family-chat/3' })
    expect(windows[1].focus).toHaveBeenCalled()

    windows = [client('/training')]
    await click('/family-chat/3')
    expect(windows[0].navigate).not.toHaveBeenCalled()
    expect(openWindow).toHaveBeenCalledWith(origin + '/family-chat/3')
  })

  it('does not take over the chat for other links, or leave the site', async () => {
    windows = [client('/family-chat/3')]
    await click('/training')
    expect(windows[0].navigate).not.toHaveBeenCalled()
    expect(openWindow).toHaveBeenLastCalledWith(origin + '/training')
    await click('https://evil.example/')
    expect(openWindow).toHaveBeenLastCalledWith('/')
  })
})
