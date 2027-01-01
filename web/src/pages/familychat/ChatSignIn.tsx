import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { useLocation } from 'react-router'
import { LogIn } from 'lucide-react'
import { useAuth } from '../../auth'
import { useChatManifest } from './chatApp'

/** Shows the chat, or a way to sign in that comes straight back to it. */
export default function ChatSignIn({ children }: { children: ReactNode }) {
  const { t } = useTranslation('familyChat')
  const { user, loading } = useAuth()
  const { pathname, search } = useLocation()
  useChatManifest()

  if (loading || user) return children
  return (
    <div className="mx-auto flex max-w-sm flex-col items-center gap-4 px-6 py-20 text-center">
      <img src="/chat-icon-192.png" alt="" className="size-24 rounded-3xl" />
      <h1 className="text-2xl font-bold">{t('title')}</h1>
      <p className="text-gray-400">{t('signIn.hint')}</p>
      <a
        href={`/api/auth/google/login?next=${encodeURIComponent(pathname + search)}`}
        className="mt-2 inline-flex items-center gap-2 rounded-lg bg-blue-600 px-5 py-3 font-medium text-white transition-colors hover:bg-blue-500"
      >
        <LogIn size={18} aria-hidden="true" />
        {t('signIn.button')}
      </a>
    </div>
  )
}
