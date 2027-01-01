import type { ChatMessage } from './useFamilyChatStream'
import type { CallKind } from './voice/useVoiceCall'

/** The kind of call a "missed call" message stands for; null for any other message. */
export function missedCallKind(msg: ChatMessage): CallKind | null {
  if (!msg.meta_json) return null
  try {
    const meta = JSON.parse(msg.meta_json) as { type?: string, kind?: string } | null
    if (meta?.type !== 'missed_call') return null
    return meta.kind === 'video' ? 'video' : 'voice'
  } catch {
    return null
  }
}
