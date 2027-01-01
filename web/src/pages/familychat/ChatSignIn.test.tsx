// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import ChatSignIn from './ChatSignIn'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k, i18n: { language: 'en' } }) }))
const auth = { user: null as { id: number } | null, loading: false }
vi.mock('../../auth', () => ({ useAuth: () => auth }))

const show = () => render(
  <MemoryRouter initialEntries={['/family-chat/3?call=a%26b']}><ChatSignIn><p>the chat</p></ChatSignIn></MemoryRouter>,
)

afterEach(() => { cleanup(); document.head.innerHTML = '' })

describe('ChatSignIn', () => {
  it('signs in and comes back to the same conversation', () => {
    auth.user = null
    show()
    expect(screen.queryByText('the chat')).toBeNull()
    const href = screen.getByRole('link', { name: 'signIn.button' }).getAttribute('href')!
    expect(new URL(href, 'https://x').searchParams.get('next')).toBe('/family-chat/3?call=a%26b')
  })

  it('shows the chat when signed in, installable as its own app', () => {
    auth.user = { id: 1 }
    document.head.innerHTML = '<link rel="manifest" href="/manifest.json">'
    const { unmount } = show()
    expect(screen.getByText('the chat')).toBeTruthy()
    const link = document.querySelector('link[rel="manifest"]')!
    expect(link.getAttribute('href')).toBe('/chat-manifest.json')
    unmount()
    expect(link.getAttribute('href')).toBe('/manifest.json')
  })
})
