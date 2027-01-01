import { useEffect, useState, type CSSProperties } from 'react'
import { useLocation, useNavigate, useParams } from 'react-router'
import ConversationList from './familychat/ConversationList'
import ChatView from './familychat/ChatView'
import NewConversationModal from './familychat/NewConversationModal'
import { FamilyChatProvider, useFamilyChat } from './familychat/FamilyChatContext'
import { useIsChatApp } from './familychat/chatApp'
import { useKeyboardInset } from '../hooks/useKeyboardInset'

function FamilyChatInner() {
  const { refreshConversations } = useFamilyChat()
  const navigate = useNavigate()
  const location = useLocation()
  const params = useParams()
  // The address holds the open conversation, so a notification can link to it
  // and the phone's back button returns to the list.
  const id = Number(params.conversationId)
  const selectedConversationId = Number.isInteger(id) && id > 0 ? id : null
  const chatApp = useIsChatApp()
  const [newConversationOpen, setNewConversationOpen] = useState(false)
  // When the mobile on-screen keyboard opens it covers the bottom of the
  // viewport. We shrink the chat shell by that amount (and use dvh instead of
  // vh) so the composer stays pinned above the keyboard and the message list
  // keeps the newest messages visible instead of scrolling off the top.
  const keyboardInset = useKeyboardInset()

  // The list has no live connection of its own: refetch when a push arrives
  // and when the app comes back to the front.
  useEffect(() => {
    const onVisible = () => { if (document.visibilityState === 'visible') refreshConversations() }
    const onMessage = (e: MessageEvent) => {
      if ((e.data as { type?: string } | null)?.type === 'chat-activity') refreshConversations()
    }
    document.addEventListener('visibilitychange', onVisible)
    navigator.serviceWorker?.addEventListener('message', onMessage)
    return () => {
      document.removeEventListener('visibilitychange', onVisible)
      navigator.serviceWorker?.removeEventListener('message', onMessage)
    }
  }, [refreshConversations])

  const handleSelectConversation = (id: number) => {
    // From one conversation to another (wide screens) replaces the entry, so
    // "back" always means the list.
    navigate(`/family-chat/${id}`, {
      replace: selectedConversationId !== null,
      state: selectedConversationId === null ? { fromList: true } : location.state,
    })
  }

  const handleOpenNewConversation = () => {
    setNewConversationOpen(true)
  }

  const handleCloseNewConversation = () => {
    setNewConversationOpen(false)
  }

  const handleConversationCreated = (id: number) => {
    setNewConversationOpen(false)
    handleSelectConversation(id)
    refreshConversations()
  }

  const handleBackToList = () => {
    if ((location.state as { fromList?: boolean } | null)?.fromList) navigate(-1)
    else navigate('/family-chat', { replace: true })
  }

  return (
    <div
      className={`flex md:h-[calc(100dvh-var(--kb,0px))] ${chatApp ? 'h-[calc(100dvh-var(--kb,0px))]' : 'h-[calc(100dvh-3.5rem-var(--kb,0px))]'}`}
      style={{ '--kb': `${keyboardInset}px` } as CSSProperties}
    >
      {/* Left column: conversation list. Hidden on mobile when a conversation is selected. */}
      <aside
        className={`${
          selectedConversationId !== null ? 'hidden md:flex' : 'flex'
        } flex-col w-full md:w-80 md:shrink-0 border-r border-gray-800 bg-gray-950`}
      >
        <ConversationList
          selectedConversationId={selectedConversationId}
          onSelectConversation={handleSelectConversation}
          onNewConversation={handleOpenNewConversation}
        />
      </aside>

      {/* Right column: chat view. Hidden on mobile when no conversation is selected. */}
      <section
        className={`${
          selectedConversationId !== null ? 'flex' : 'hidden md:flex'
        } flex-1 min-w-0 flex-col`}
      >
        <ChatView
          key={selectedConversationId ?? 'none'}
          conversationId={selectedConversationId}
          onBack={handleBackToList}
        />
      </section>

      <NewConversationModal
        open={newConversationOpen}
        onClose={handleCloseNewConversation}
        onCreated={handleConversationCreated}
      />
    </div>
  )
}

export default function FamilyChat() {
  return (
    <FamilyChatProvider>
      <FamilyChatInner />
    </FamilyChatProvider>
  )
}
