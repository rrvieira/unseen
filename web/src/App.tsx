import { EyeOff, Popcorn, RotateCw, SettingsIcon, X, type LucideIcon } from 'lucide-react'
import { useCallback, useEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react'
import { ApiError, fetchStatus, refresh, type Status } from './api'
import { HiddenPage } from './components/HiddenPage'
import { PicksPage } from './components/PicksPage'
import { SettingsPage } from './components/SettingsPage'
import { State } from './components/State'
import { formatWhen, plural } from './format'
import type { Notice } from './notice'

type Tab = 'picks' | 'hidden' | 'settings'

/** The browser URL is the tab shown. */
const TABS: { tab: Tab; path: string; label: string; icon: LucideIcon }[] = [
  { tab: 'picks', path: '/', label: 'Tonight', icon: Popcorn },
  { tab: 'hidden', path: '/hidden', label: 'Hidden', icon: EyeOff },
  { tab: 'settings', path: '/settings', label: 'Settings', icon: SettingsIcon },
]

function readTab(): Tab {
  const path = window.location.pathname.replace(/\/+$/, '') || '/'
  return TABS.find((t) => t.path === path)?.tab ?? 'picks'
}

const NOTICE_MS = 8000

/** How often the status reloads while shown: the library is read on its own. */
const RELOAD_MS = 60_000

/** True for a click the app should handle itself, rather than letting the
 *  browser open the link in a new tab or window. */
const isPlainClick = (ev: MouseEvent) => ev.button === 0 && !ev.metaKey && !ev.ctrlKey && !ev.shiftKey && !ev.altKey

export default function App() {
  const [tab, setTab] = useState(readTab)
  const [status, setStatus] = useState<Status | null>(null)
  const [statusError, setStatusError] = useState<Error | null>(null)
  const [reloads, setReloads] = useState(0)
  // Changing it remounts the page shown, which loads it again.
  const [page, setPage] = useState(0)
  const [refreshing, setRefreshing] = useState(false)
  const [notice, setNotice] = useState<Notice | null>(null)
  // Whether the settings shown have changes not saved yet.
  const settingsDirty = useRef(false)
  const onSettingsDirty = useCallback((dirty: boolean) => {
    settingsDirty.current = dirty
  }, [])

  const open = useCallback((next: Tab) => {
    if (next !== 'settings' && settingsDirty.current && !window.confirm('Discard the changes to the settings?')) return
    const path = TABS.find((t) => t.tab === next)!.path
    if (window.location.pathname !== path) history.pushState(null, '', path)
    setTab(next)
    window.scrollTo(0, 0)
  }, [])

  const reload = useCallback(() => setReloads((n) => n + 1), [])

  useEffect(() => {
    const onPopState = () => setTab(readTab())
    const onVisible = () => {
      if (document.visibilityState === 'visible') reload()
    }
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') reload()
    }, RELOAD_MS)
    window.addEventListener('popstate', onPopState)
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      clearInterval(timer)
      window.removeEventListener('popstate', onPopState)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [reload])

  useEffect(() => {
    const ctrl = new AbortController()
    fetchStatus(ctrl.signal)
      .then((st) => {
        setStatus(st)
        setStatusError(null)
      })
      .catch((err: Error) => {
        if (!ctrl.signal.aborted) setStatusError(err)
      })
    return () => ctrl.abort()
  }, [reloads])

  useEffect(() => {
    if (!notice) return
    const timer = setTimeout(() => setNotice(null), NOTICE_MS)
    return () => clearTimeout(timer)
  }, [notice])

  const readNow = async () => {
    setRefreshing(true)
    try {
      setStatus(await refresh())
      setPage((n) => n + 1)
    } catch (err) {
      setNotice({ text: `Couldn’t read the library: ${(err as ApiError).message}`, failed: true })
    } finally {
      setRefreshing(false)
    }
  }

  let content: ReactNode
  if (tab === 'settings') {
    content = (
      <SettingsPage
        onDirtyChange={onSettingsDirty}
        onSaved={() => {
          setNotice({ text: 'Settings saved.' })
          reload()
        }}
      />
    )
  } else if (status && !status.configured) {
    content = (
      <State icon={<Popcorn size={40} />} title="Unseen isn’t set up yet">
        <p>It needs to reach Plex before it can suggest anything.</p>
        <div className="state-actions">
          <button type="button" className="btn primary" onClick={() => open('settings')}>
            <SettingsIcon size={16} aria-hidden /> Settings
          </button>
        </div>
      </State>
    )
  } else if (!status && statusError) {
    content = (
      <State icon={<X size={40} />} title="Couldn’t reach Unseen">
        <p>{statusError.message}</p>
        <div className="state-actions">
          <button type="button" className="btn" onClick={reload}>
            <RotateCw size={16} aria-hidden /> Retry
          </button>
        </div>
      </State>
    )
  } else if (status) {
    content = tab === 'hidden' ? <HiddenPage key={page} onNotice={setNotice} /> : <PicksPage key={page} onNotice={setNotice} />
  }

  return (
    <div className="app">
      <header className="topbar">
        <a
          className="brand"
          href="/"
          onClick={(ev) => {
            if (isPlainClick(ev)) {
              ev.preventDefault()
              open('picks')
            }
          }}
        >
          <Popcorn size={22} aria-hidden />
          <span>Unseen</span>
        </a>
        <nav className="tabs" aria-label="Pages">
          {TABS.map(({ tab: t, path, label, icon: Icon }) => (
            <a
              key={t}
              href={path}
              className="tab"
              aria-current={tab === t ? 'page' : undefined}
              onClick={(ev) => {
                if (isPlainClick(ev)) {
                  ev.preventDefault()
                  open(t)
                }
              }}
            >
              <Icon size={16} aria-hidden />
              <span className="tab-label">{label}</span>
            </a>
          ))}
        </nav>
      </header>

      {notice && (
        <div className={`notice${notice.failed ? ' error' : ''}`} role="status">
          <span>{notice.text}</span>
          <button type="button" className="icon-btn" aria-label="Dismiss" onClick={() => setNotice(null)}>
            <X size={16} />
          </button>
        </div>
      )}
      {status?.configured && tab !== 'settings' && <LibraryNotices status={status} />}

      <main>
        {content}
        {status?.configured && tab === 'picks' && (
          <LibraryLine status={status} refreshing={refreshing || status.library.reading} onRefresh={readNow} />
        )}
      </main>
    </div>
  )
}

/** What fails in reading the library or its ratings. */
function LibraryNotices({ status }: { status: Status }) {
  const { library } = status
  return (
    <>
      {library.error && (
        <div className="notice error" role="alert">
          <span>
            Reading the library failed: {library.error}.{library.readAt ? ' The suggestions come from the read before.' : ''}
          </span>
        </div>
      )}
      {library.ratingsError && (
        <div className="notice warning" role="status">
          <span>Couldn’t read IMDb’s ratings: {library.ratingsError}. Those read before, or else Plex’s, stand in.</span>
        </div>
      )}
    </>
  )
}

interface LibraryLineProps {
  status: Status
  refreshing: boolean
  onRefresh: () => void
}

/** How many movies the library holds, and when it was read. */
function LibraryLine({ status, refreshing, onRefresh }: LibraryLineProps) {
  const { library } = status
  const parts: string[] = []
  if (library.readAt) parts.push(`${plural(library.movies, 'movie')}, read ${formatWhen(library.readAt)}`)
  if (library.ratedAt) parts.push(`IMDb ratings of ${formatWhen(library.ratedAt)}`)
  return (
    <div className="status-line">
      <span>{parts.join(' · ')}</span>
      <button type="button" className="btn small" disabled={refreshing} onClick={onRefresh}>
        <RotateCw size={14} className={refreshing ? 'spin' : undefined} aria-hidden /> {refreshing ? 'Reading…' : 'Read now'}
      </button>
    </div>
  )
}
