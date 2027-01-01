export type ServiceName = 'sonarr' | 'radarr' | 'sabnzbd' | 'plex'

export type ProblemCode =
  | 'not_configured' | 'unreachable' | 'front_login' | 'login_page' | 'wrong_key'
  | 'moved' | 'not_found' | 'rejected' | 'unexpected'

export interface Problem {
  code: ProblemCode
  detail?: string
}

export type Problems = Partial<Record<ServiceName, Problem>>

export type DownloadState = 'downloading' | 'queued' | 'paused' | 'unpacking' | 'importing' | 'waiting' | 'failed'
export type Priority = 'low' | 'normal' | 'high'

export interface Download {
  id: string
  source?: string
  source_id?: number
  title: string
  detail?: string
  release?: string
  size_mb: number
  left_mb: number
  time_left?: string
  state: DownloadState
  priority?: string
  problem?: string
}

export interface Downloads {
  paused: boolean
  speed_kbps: number
  time_left?: string
  left_mb: number
  items: Download[]
  failed: Download[]
  problems: Problems
}

export interface MediaTitle {
  kind: 'episode' | 'movie'
  id: number
  title: string
  detail?: string
  date?: string
  release?: 'cinema' | 'digital' | 'physical'
  has_file: boolean
}

export interface Disk {
  label: string
  free_gb: number
  total_gb: number
}

export interface Playing {
  title: string
  detail?: string
  user?: string
  player?: string
  paused: boolean
  progress: number
  converting: boolean
}

export interface Overview {
  upcoming: MediaTitle[]
  disks: Disk[]
  playing: Playing[]
  problems: Problems
}

export interface Missing {
  episodes: MediaTitle[]
  episode_count: number
  movies: MediaTitle[]
  movie_count: number
  problems: Problems
}

export interface Watched {
  account_id: number
  person: string
  kind: 'episode' | 'movie'
  title: string
  detail?: string
  at: string
}

export interface WatchedPage {
  entries: Watched[]
  people: { id: number; name: string }[]
  more: boolean
  problems: Problems
}

export interface WatchProgress {
  next: { kind: 'episode' | 'movie'; title: string; detail?: string; progress: number; left_min?: number }[]
  series: { title: string; seen: number; episodes: number }[]
  problems: Problems
}

export type SearchKind = 'series' | 'movie'

export interface Found {
  external_id: number
  title: string
  year: number
  overview?: string
  poster?: string
  in_library: boolean
}

export interface Options {
  profiles: { id: number; name: string }[]
  folders: string[]
}

export interface Release {
  guid: string
  indexer_id: number
  title: string
  indexer: string
  quality: string
  size_mb: number
  age_days: number
  score: number
  approved: boolean
  reasons: string[]
}

export interface Settings {
  services: { service: ServiceName; url: string; has_key: boolean }[]
  username: string
  has_password: boolean
}

export interface TestResult {
  ok: boolean
  version?: string
  problem?: Problem
}

export type DownloadAction =
  | { action: 'pause_all' | 'resume_all' }
  | { action: 'pause' | 'resume' | 'top' | 'retry' | 'remove_failed'; id: string }
  | { action: 'priority'; id: string; priority: Priority }
  | { action: 'remove'; id: string; source?: string; source_id?: number; another: boolean }

/** An app said no, or could not be reached; `problem` says why. */
export class MediaError extends Error {
  problem?: Problem
  constructor(message: string, problem?: Problem) {
    super(message)
    this.problem = problem
  }
}

async function call<T>(path: string, method = 'GET', body?: unknown, signal?: AbortSignal): Promise<T> {
  const res = await fetch(`/api/media/${path}`, {
    method,
    credentials: 'include',
    signal,
    headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) {
    const reply = (await res.json().catch(() => null)) as { error?: string; problem?: Problem } | null
    throw new MediaError(reply?.error ?? `HTTP ${res.status}`, reply?.problem)
  }
  return (res.status === 204 ? undefined : await res.json()) as T
}

const q = encodeURIComponent

export const api = {
  downloads: (signal?: AbortSignal) => call<Downloads>('downloads', 'GET', undefined, signal),
  act: (a: DownloadAction) => call<void>('downloads', 'POST', a),
  overview: (signal?: AbortSignal) => call<Overview>('overview', 'GET', undefined, signal),
  missing: (signal?: AbortSignal) => call<Missing>('missing', 'GET', undefined, signal),
  watched: (account: number | null, offset: number, signal?: AbortSignal) =>
    call<WatchedPage>(`watched?offset=${offset}${account === null ? '' : `&account=${account}`}`, 'GET', undefined, signal),
  progress: (signal?: AbortSignal) => call<WatchProgress>('progress', 'GET', undefined, signal),
  searchNow: (kind: string, id: number) => call<unknown>('missing/search', 'POST', { kind, id }),
  releases: (kind: string, id: number, signal?: AbortSignal) =>
    call<{ releases: Release[] }>(`releases?kind=${q(kind)}&id=${id}`, 'GET', undefined, signal).then(r => r.releases),
  grab: (kind: string, r: Release) => call<unknown>('releases', 'POST', { kind, guid: r.guid, indexer_id: r.indexer_id }),
  search: (kind: SearchKind, term: string, signal?: AbortSignal) =>
    call<{ results: Found[] }>(`search?kind=${kind}&q=${q(term)}`, 'GET', undefined, signal).then(r => r.results),
  options: (kind: SearchKind) => call<Options>(`options?kind=${kind}`),
  add: (a: { kind: SearchKind; external_id: number; profile_id: number; folder: string; monitor: string }) => call<unknown>('add', 'POST', a),
  settings: (signal?: AbortSignal) => call<Settings>('settings', 'GET', undefined, signal),
  saveLogin: (username: string, password: string) => call<void>('settings/login', 'PUT', { username, password }),
  saveService: (service: ServiceName, url: string, key: string) => call<void>(`settings/${service}`, 'PUT', { url, key }),
  removeService: (service: ServiceName) => call<void>(`settings/${service}`, 'DELETE'),
  test: (service: ServiceName) => call<TestResult>(`settings/${service}/test`, 'POST'),
  plexStart: () => call<{ id: number; url: string }>('plex/sign-in', 'POST'),
  plexFinish: (id: number) => call<{ done: boolean }>(`plex/sign-in/${id}`, 'POST'),
}

export const SERVICES: ServiceName[] = ['sonarr', 'radarr', 'sabnzbd', 'plex']
export const SERVICE_LABEL: Record<ServiceName, string> = { sonarr: 'Sonarr', radarr: 'Radarr', sabnzbd: 'SABnzbd', plex: 'Plex' }

/** True when no app has an address yet. */
export const nothingSetUp = (p: Problems) => SERVICES.every(s => p[s]?.code === 'not_configured')
