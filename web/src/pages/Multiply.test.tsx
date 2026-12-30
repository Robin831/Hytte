// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import Multiply from './Multiply'

function mockT(key: string, opts?: Record<string, unknown>): string {
  return opts ? `${key}:${Object.entries(opts).map(([k, v]) => `${k}=${v}`).join(',')}` : key
}
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: mockT, i18n: { language: 'en' } }),
  initReactI18next: { type: '3rdParty', init: () => {} },
}))

function mockFetch() {
  const bodies: Record<string, unknown>[] = []
  vi.stubGlobal('fetch', vi.fn(async (_url: string, init?: RequestInit) => {
    bodies.push(JSON.parse(String(init?.body)))
    return new Response('{}', { status: 201 })
  }))
  return bodies
}

const open = (level: number) => {
  render(<MemoryRouter><Multiply /></MemoryRouter>)
  fireEvent.click(screen.getByRole('button', { name: new RegExp(`^${level} ·`) }))
}
const factors = () => screen.getByRole('heading', { level: 2 }).textContent!.split(' × ').map(Number)
const answer = (n: number) => {
  const box = screen.getByRole('textbox')
  fireEvent.change(box, { target: { value: String(n) } })
  fireEvent.submit(box.closest('form')!)
}

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('Gangesprint', () => {
  it('takes an answer, records it and goes on to a new pair', async () => {
    const bodies = mockFetch()
    open(4)
    const [a, b] = factors()
    answer(a * b)
    expect(screen.getByText(/practice.correct/)).toBeTruthy()
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]).toMatchObject({ level: 4, a, b, answer: a * b, hints: 0, slip: '' })
    fireEvent.click(screen.getByRole('button', { name: /practice.next/ }))
    expect(screen.getByRole('textbox')).toHaveValue('')
  })

  it('shows the working and the likely slip after a wrong answer', async () => {
    const bodies = mockFetch()
    open(3)
    const [a, b] = factors()
    fireEvent.click(screen.getByRole('button', { name: /practice.hint/ }))
    answer(a * b * 10)
    expect(screen.getByText(`practice.wrong:answer=${a * b}`)).toBeTruthy()
    expect(screen.getByText('practice.slip.place')).toBeTruthy()
    expect(screen.getByText(/practice.easiest/)).toBeTruthy()
    await waitFor(() => expect(bodies[0]).toMatchObject({ hints: 1, slip: 'place' }))
  })

  it('walks through the shortcut and its steps on level 1, recording once', async () => {
    const bodies = mockFetch()
    open(1)
    const [, a, b] = /a=(\d+),b=(\d+)/.exec(screen.getByRole('heading', { level: 2 }).textContent!)!.map(Number)
    fireEvent.click(screen.getAllByRole('button', { name: /^technique\./ })[0])
    for (let i = 0; i < 6; i++) {
      fireEvent.click(screen.getByRole('button', { name: /practice.next/ }))
      const [, step, total] = /step=(\d+),total=(\d+)/.exec(screen.getByText(/practice.stepOf/).textContent!)!.map(Number)
      answer(step === total ? a * b : 1_000)
      if (step === total) break
    }
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]).toMatchObject({ level: 1, a, b, answer: a * b })
    expect(bodies[0].hints).toBeGreaterThan(0) // missed steps count as help
  })

  it('runs out of time on the master level', async () => {
    vi.useFakeTimers()
    const bodies = mockFetch()
    open(5)
    expect(screen.queryByRole('button', { name: /practice.hint/ })).toBeNull()
    await act(async () => { await vi.advanceTimersByTimeAsync(31_000) })
    expect(screen.getByText(/practice.timeUp/)).toBeTruthy()
    expect(bodies).toHaveLength(1)
    expect(bodies[0]).toMatchObject({ level: 5, answer: -1, slip: 'timeout' })
  })

  it('works out any pair on the Learn tab', () => {
    render(<MemoryRouter><Multiply /></MemoryRouter>)
    fireEvent.click(screen.getByRole('tab', { name: 'tabs.learn' }))
    fireEvent.change(screen.getByLabelText('learn.tryFirst'), { target: { value: '88' } })
    fireEvent.change(screen.getByLabelText('learn.trySecond'), { target: { value: '25' } })
    expect(screen.getByText('22 × 100 = 2200')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('learn.trySecond'), { target: { value: '5' } })
    expect(screen.getByText('learn.tryInvalid')).toBeTruthy()
  })
})
