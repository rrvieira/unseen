/** A member of the household: a user of the server owner's Plex Home. */
export interface Member {
  /** Their plex.tv account's. */
  id: number
  name: string
  owner?: boolean
}

/** How things stand. */
export interface Status {
  /** False until Plex is set up. */
  configured: boolean
  /** The household, as last obtained from plex.tv. */
  members: Member[]
  library: {
    reading: boolean
    readAt?: string
    next?: string
    /** Why the last read failed, if it did. */
    error?: string
    movies: number
    /** When IMDb's ratings were last read, and why they couldn't be since. */
    ratedAt?: string
    ratingsError?: string
  }
}

export interface Genre {
  name: string
  /** How many movies of the library have it. */
  movies: number
}

export interface Movie {
  /** Its IMDb ID, or else an ID of Plex's. */
  key: string
  title: string
  year?: number
  minutes?: number
  genres: string[]
  summary: string
  /** E.g. "M/16" or "PG-13". */
  contentRating?: string
  /** IMDb's, and how many votes it averages. */
  rating?: number
  votes?: number
  /** Its saga, if any. */
  collection?: string
  posterUrl?: string
  /** The page of app.plex.tv that plays it. */
  plexUrl: string
  imdbUrl?: string
  /** Never to be suggested again. */
  hidden?: boolean
}

/** Movies suggested, and what for. */
export interface Pick {
  at: string
  members: number[]
  genres: string[]
  /** 0 for any length. */
  maxMinutes: number
  /** How many movies could have been suggested. */
  matching: number
  /** How many of those suggested were recently already, since too few others
   *  were left. */
  repeated: number
  movies: Movie[]
}

/** What the page of suggestions starts from. */
export interface Picks {
  members: Member[]
  /** Who watch unless chosen otherwise. */
  defaultMembers: number[]
  genres: Genre[]
  last?: Pick
  cooldownDays: number
}

export interface PickRequest {
  members: number[]
  genres: string[]
  maxMinutes: number
}

export interface HiddenMovie {
  key: string
  title: string
  year?: number
  hiddenAt: string
}

/** The settings as edited. The token is never sent back: left empty, the
 *  saved one is kept. */
export interface Settings {
  plex: {
    url: string
    token: string
  }
  picks: {
    /** Who watch by default, by plex.tv account ID: the owner when none. */
    members: number[]
    /** How long a movie suggested stays off the suggestions. */
    cooldownDays: number
  }
}

/** What is missing or invalid, by field: its path, e.g. "plex.url". */
export type Problems = Record<string, string>

export interface SettingsState {
  settings: Settings
  /** Which credentials are set, by field. */
  secrets: Record<string, boolean>
  /** What keeps the saved settings from being used. */
  problems: Problems
}

export interface PlexServer {
  name: string
  version: string
  members: Member[]
}

export class ApiError extends Error {
  status: number
  /** What is wrong with what was sent, by field, if that is why. */
  problems?: Problems

  constructor(status: number, message: string, problems?: Problems) {
    super(message)
    this.status = status
    this.problems = problems
  }
}

interface RequestOptions {
  signal?: AbortSignal
  /** Sent as JSON. */
  body?: unknown
}

async function request<T>(method: string, url: string, { signal, body }: RequestOptions = {}): Promise<T> {
  const init: RequestInit = { method, signal }
  if (body !== undefined) {
    init.headers = { 'Content-Type': 'application/json' }
    init.body = JSON.stringify(body)
  }
  const res = await fetch(url, init)
  if (!res.ok) {
    const text = await res.text()
    let message = text.trim() || res.statusText
    let problems: Problems | undefined
    try {
      const data = JSON.parse(text) as { error?: string; problems?: Problems }
      message = data.error ?? message
      problems = data.problems
    } catch {
      // Not a JSON error, e.g. from a proxy: keep the text.
    }
    throw new ApiError(res.status, message, problems)
  }
  return (res.status === 204 ? undefined : await res.json()) as T
}

export const fetchStatus = (signal?: AbortSignal) => request<Status>('GET', '/api/status', { signal })

/** Reads the library now, and resolves once done. */
export const refresh = () => request<Status>('POST', '/api/refresh')

export const fetchPicks = (signal?: AbortSignal) => request<Picks>('GET', '/api/picks', { signal })

/** Suggests movies none of the members saw. */
export const suggest = (req: PickRequest) => request<Pick>('POST', '/api/picks', { body: req })

export const fetchHidden = (signal?: AbortSignal) => request<HiddenMovie[]>('GET', '/api/hidden', { signal })

/** Has a movie never suggested again. */
export const hide = (key: string) => request<void>('POST', '/api/hidden', { body: { key } })

/** Lets a hidden movie be suggested again. */
export const unhide = (key: string) => request<void>('DELETE', `/api/hidden/${encodeURIComponent(key)}`)

export const fetchSettings = (signal?: AbortSignal) => request<SettingsState>('GET', '/api/settings', { signal })

/** Saves the settings. Fails with problems when some are missing or invalid. */
export const saveSettings = (settings: Settings) => request<SettingsState>('PUT', '/api/settings', { body: settings })

/** Reaches Plex and plex.tv; an empty token stands for the saved one. */
export const testPlex = (plex: Settings['plex']) => request<PlexServer>('POST', '/api/settings/plex/test', { body: plex })

/** A sign-in to plex.tv under way: the owner lets it at url. */
export interface PlexSignIn {
  id: number
  url: string
  expiresAt: string
}

/** Asks plex.tv for a PIN, for the owner to let Unseen sign in with. */
export const startPlexSignIn = () => request<PlexSignIn>('POST', '/api/settings/plex/signin')

/** Whether the owner let it sign in, and, once they did, the token it got.
 *  Fails with status 410 once the sign-in expired. */
export const checkPlexSignIn = (id: number) =>
  request<{ done: boolean; token?: string; account?: string }>('GET', `/api/settings/plex/signin/${id}`)
