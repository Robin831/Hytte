import { useCallback, useEffect, useRef, useState } from 'react'

/**
 * Loads now and then every `ms` while the page is on screen. A failed refresh
 * keeps what was shown. `load` must be stable.
 */
export function usePoll<T>(load: (signal: AbortSignal) => Promise<T>, ms: number) {
  const [data, setData] = useState<T | null>(null)
  const [failed, setFailed] = useState(false)
  const [round, setRound] = useState(0)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)

  useEffect(() => {
    const controller = new AbortController()
    const run = async () => {
      clearTimeout(timer.current)
      if (document.visibilityState === 'hidden') return
      try {
        const d = await load(controller.signal)
        if (controller.signal.aborted) return
        setData(d)
        setFailed(false)
      } catch {
        if (controller.signal.aborted) return
        setFailed(true)
      }
      clearTimeout(timer.current)
      timer.current = setTimeout(() => { void run() }, ms)
    }
    const onVisible = () => { if (document.visibilityState === 'visible') void run() }
    void run()
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      controller.abort()
      clearTimeout(timer.current)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [load, ms, round])

  const reload = useCallback(() => setRound(r => r + 1), [])
  return { data, failed, reload }
}
