import { useEffect, useState } from 'react'
import { useLocation } from 'react-router'

/** True while Hytte runs as an installed app, without the browser's own bars. */
function useStandalone(): boolean {
  const [standalone, setStandalone] = useState(() => window.matchMedia?.('(display-mode: standalone)').matches ?? false)
  useEffect(() => {
    const query = window.matchMedia?.('(display-mode: standalone)')
    if (!query?.addEventListener) return
    const update = () => setStandalone(query.matches)
    query.addEventListener('change', update)
    return () => query.removeEventListener('change', update)
  }, [])
  return standalone
}

/** The chat as an app: it gets the whole screen, without Hytte's menu. */
export function useIsChatApp(): boolean {
  const { pathname } = useLocation()
  const standalone = useStandalone()
  return standalone && (pathname === '/family-chat' || pathname.startsWith('/family-chat/'))
}

/** Lets the browser install the chat as an app of its own. */
export function useChatManifest() {
  useEffect(() => {
    const link = document.querySelector('link[rel="manifest"]')
    const title = document.title
    link?.setAttribute('href', '/chat-manifest.json')
    document.title = 'Hytte Chat'
    return () => {
      link?.setAttribute('href', '/manifest.json')
      document.title = title
    }
  }, [])
}
