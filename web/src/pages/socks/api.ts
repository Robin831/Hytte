export interface Box { x0: number; y0: number; x1: number; y1: number }

export interface Sock {
  id: number
  description: string
  since: string
  box?: Box
  partner_id?: number
  sure?: boolean
}

export interface Photo {
  id: number
  state: 'reading' | 'review' | 'failed'
  socks: Sock[]
}

export interface Socks {
  photo: Photo | null
  waiting: Sock[]
  pairs: number
}

export class SockError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

async function call<T>(path: string, method = 'GET', body?: unknown, signal?: AbortSignal): Promise<T> {
  const res = await fetch(`/api/socks${path}`, {
    method,
    credentials: 'include',
    signal,
    headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) {
    const reply = (await res.json().catch(() => null)) as { error?: string } | null
    throw new SockError(res.status, reply?.error ?? `HTTP ${res.status}`)
  }
  const text = await res.text()
  return (text ? JSON.parse(text) : undefined) as T
}

export const api = {
  list: (signal?: AbortSignal) => call<Socks>('', 'GET', undefined, signal),
  addPhoto: (data: string) => call<{ id: number }>('/photos', 'POST', { data }),
  retry: (id: number) => call<void>(`/photos/${id}/retry`, 'POST'),
  drop: (id: number) => call<void>(`/photos/${id}`, 'DELETE'),
  settle: (id: number, pairs: [number, number][], leftOut: number[]) => call<void>(`/photos/${id}/settle`, 'POST', { pairs, left_out: leftOut }),
  pair: (ids: [number, number]) => call<void>('/pair', 'POST', { ids }),
  remove: (ids: number[]) => call<void>('/remove', 'POST', { ids }),
}

export const sockPicture = (id: number) => `/api/socks/${id}/picture`
export const photoPicture = (id: number) => `/api/socks/photos/${id}/picture`
