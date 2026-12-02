import { CircleAlert, LogIn, PlugZap, Undo2 } from 'lucide-react'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import {
  ApiError,
  checkPlexSignIn,
  fetchPicks,
  fetchSettings,
  saveSettings,
  startPlexSignIn,
  testPlex,
  type Member,
  type Problems,
  type Settings,
  type SettingsState,
} from '../api'
import { FieldNote, SecretField, TextField } from './fields'
import { State } from './State'

/** The settings as edited: the days stay text until saved. */
type Draft = Omit<Settings, 'picks'> & { picks: { members: number[]; cooldownDays: string } }

const toDraft = (s: Settings): Draft => ({ ...s, picks: { ...s.picks, cooldownDays: String(s.picks.cooldownDays) } })

interface Props {
  /** Called once the settings are saved. */
  onSaved: (state: SettingsState) => void
  /** Called with whether there are changes not saved yet. */
  onDirtyChange: (dirty: boolean) => void
}

/** How to reach Plex, who watches by default, and how long suggestions stay
 *  away. */
export function SettingsPage({ onSaved, onDirtyChange }: Props) {
  const [saved, setSaved] = useState<SettingsState | null>(null)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [problems, setProblems] = useState<Problems>({})
  const [members, setMembers] = useState<Member[]>([])
  const [loadError, setLoadError] = useState<string | null>(null)
  const [loads, setLoads] = useState(0)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)

  useEffect(() => {
    const ctrl = new AbortController()
    fetchSettings(ctrl.signal)
      .then((state) => {
        setSaved(state)
        setDraft(toDraft(state.settings))
        setProblems(state.problems)
        setLoadError(null)
      })
      .catch((err: Error) => {
        if (!ctrl.signal.aborted) setLoadError(err.message)
      })
    // The household, once Plex is set up; until then, its test tells.
    fetchPicks(ctrl.signal)
      .then((p) => setMembers(p.members))
      .catch(() => {})
    return () => ctrl.abort()
  }, [loads])

  const dirty = saved !== null && draft !== null && JSON.stringify(draft) !== JSON.stringify(toDraft(saved.settings))
  useEffect(() => onDirtyChange(dirty), [dirty, onDirtyChange])
  useEffect(() => () => onDirtyChange(false), [onDirtyChange])
  useEffect(() => {
    if (!dirty) return
    const onBeforeUnload = (ev: BeforeUnloadEvent) => ev.preventDefault()
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [dirty])

  if (!saved || !draft) {
    return loadError ? (
      <State icon={<CircleAlert size={40} />} title="Couldn’t load the settings">
        <p>{loadError}</p>
        <div className="state-actions">
          <button type="button" className="btn" onClick={() => setLoads((n) => n + 1)}>
            Retry
          </button>
        </div>
      </State>
    ) : null
  }

  const forget = (...fields: string[]) =>
    setProblems((p) => {
      const rest = { ...p }
      for (const f of fields) delete rest[f]
      return rest
    })

  const setPlex = (change: Partial<Draft['plex']>) => {
    setDraft((d) => d && { ...d, plex: { ...d.plex, ...change } })
    forget(...Object.keys(change).map((k) => `plex.${k}`))
  }

  const setPicks = (change: Partial<Draft['picks']>) => {
    setDraft((d) => d && { ...d, picks: { ...d.picks, ...change } })
    forget(...Object.keys(change).map((k) => `picks.${k}`))
  }

  const save = async (ev: FormEvent) => {
    ev.preventDefault()
    setSaveError(null)
    const days = draft.picks.cooldownDays.trim()
    if (!/^\d+$/.test(days)) {
      setProblems((p) => ({ ...p, 'picks.cooldownDays': 'Enter a whole number' }))
      setSaveError('Some fields are invalid.')
      return
    }
    setSaving(true)
    try {
      const state = await saveSettings({ ...draft, picks: { ...draft.picks, cooldownDays: Number(days) } })
      setSaved(state)
      setDraft(toDraft(state.settings))
      setProblems(state.problems)
      onSaved(state)
      if (members.length === 0) setLoads((n) => n + 1)
    } catch (err) {
      const e = err as ApiError
      if (e.problems) {
        setProblems(e.problems)
        setSaveError(`${e.message}.`)
      } else {
        setSaveError(`Couldn’t save: ${e.message}`)
      }
    } finally {
      setSaving(false)
    }
  }

  const discard = () => {
    setDraft(toDraft(saved.settings))
    setProblems(saved.problems)
    setSaveError(null)
  }

  const owner = members.find((m) => m.owner)

  return (
    <form className="settings" onSubmit={save} noValidate>
      {Object.keys(saved.problems).length > 0 && (
        <div className="notice error" role="status">
          <span>Unseen suggests nothing until the settings marked below are complete.</span>
        </div>
      )}

      <section className="settings-section" aria-labelledby="settings-plex">
        <h2 id="settings-plex">Plex</h2>
        <p className="section-hint">
          Unseen suggests the movies of its libraries. What each member of the household saw, or marked as seen, or started,
          is Plex’s own: the household is the server owner’s Plex Home, as plex.tv tells.
        </p>
        <div className="fields">
          <TextField
            label="Address"
            type="url"
            placeholder="http://192.168.1.10:32400"
            value={draft.plex.url}
            problem={problems['plex.url']}
            onChange={(url) => setPlex({ url })}
          />
          <PlexSignIn onToken={(token) => setPlex({ token })} />
          <SecretField
            label="Token"
            saved={saved.secrets['plex.token'] ?? false}
            hint={
              saved.secrets['plex.token'] && !draft.plex.token
                ? undefined
                : 'Signing in fills it in. It must be the server owner’s: only they can tell what the others saw.'
            }
            value={draft.plex.token}
            problem={problems['plex.token']}
            onChange={(token) => setPlex({ token })}
          />
          <PlexTest plex={draft.plex} onProblems={(p) => setProblems((cur) => ({ ...cur, ...p }))} onMembers={setMembers} />
        </div>
      </section>

      <section className="settings-section" aria-labelledby="settings-picks">
        <h2 id="settings-picks">Suggestions</h2>
        <p className="section-hint">
          Three movies at a time, that nobody watching saw, the better rated on IMDb more likely. Of a saga, only the first
          not seen yet.
        </p>
        <div className="fields">
          <fieldset className="field">
            <legend>Who’s watching, unless chosen otherwise</legend>
            {members.length > 0 ? (
              <div className="chips">
                {members.map((m) => (
                  <button
                    key={m.id}
                    type="button"
                    className="chip"
                    aria-pressed={draft.picks.members.includes(m.id)}
                    onClick={() => {
                      const cur = draft.picks.members
                      setPicks({ members: cur.includes(m.id) ? cur.filter((id) => id !== m.id) : [...cur, m.id] })
                    }}
                  >
                    {m.name}
                  </button>
                ))}
              </div>
            ) : null}
            <FieldNote
              id="settings-members-note"
              hint={
                members.length === 0
                  ? 'The household shows here once Plex is set up.'
                  : draft.picks.members.length === 0
                    ? `None chosen: ${owner?.name ?? 'the owner'} alone.`
                    : 'Chosen again on the page of suggestions, whenever others watch.'
              }
            />
          </fieldset>
          <TextField
            label="Keep a movie suggested away for (days)"
            inputMode="numeric"
            className="short"
            hint="It isn’t suggested again for that long, unless too few others are left. From 0 to 365."
            value={draft.picks.cooldownDays}
            problem={problems['picks.cooldownDays']}
            onChange={(cooldownDays) => setPicks({ cooldownDays })}
          />
        </div>
      </section>

      <div className="save-bar">
        <span className={`save-status${saveError ? ' failed' : ''}`} role="status">
          {saveError ?? (dirty ? 'Unsaved changes' : '')}
        </span>
        <button type="button" className="btn" disabled={!dirty || saving} onClick={discard}>
          <Undo2 size={16} aria-hidden /> Discard
        </button>
        <button type="submit" className="btn primary" disabled={!dirty || saving}>
          {saving ? 'Saving…' : 'Save'}
        </button>
      </div>
    </form>
  )
}

/** How often a sign-in in progress is checked. */
const SIGN_IN_POLL_MS = 2000

/** Signs Unseen in to plex.tv, as the owner lets it in a popup, for a token
 *  of its own, which plex.tv lists among the account's devices as Unseen, to
 *  revoke apart from the others. */
function PlexSignIn({ onToken }: { onToken: (token: string) => void }) {
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null)
  // Set to stop waiting: on cancel, and once the page goes.
  const stop = useRef(false)
  useEffect(
    () => () => {
      stop.current = true
    },
    [],
  )

  const signIn = async () => {
    // Opened in the click itself, so that popup blockers let it through.
    const popup = window.open('', 'plex-sign-in', 'width=600,height=720')
    stop.current = false
    setBusy(true)
    setResult(null)
    try {
      const si = await startPlexSignIn()
      if (popup) popup.location.href = si.url
      else window.open(si.url, '_blank')
      const expires = new Date(si.expiresAt).getTime()
      let closed = false
      while (!stop.current && Date.now() < expires) {
        await new Promise((r) => setTimeout(r, SIGN_IN_POLL_MS))
        if (stop.current) break
        const r = await checkPlexSignIn(si.id)
        if (r.done && r.token) {
          popup?.close()
          onToken(r.token)
          setResult({ ok: true, text: `Signed in as ${r.account}: save to keep it.` })
          return
        }
        // The popup closed without signing in: one more look, then give up.
        if (closed) break
        closed = !!popup?.closed
      }
      popup?.close()
      setResult({ ok: false, text: stop.current || closed ? 'Not signed in.' : 'The sign-in expired: start again.' })
    } catch (err) {
      popup?.close()
      setResult({ ok: false, text: (err as ApiError).message })
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="connection">
      {busy ? (
        <>
          <span className="field-note">Waiting for you to sign in on plex.tv…</span>
          <button
            type="button"
            className="link-btn"
            onClick={() => {
              stop.current = true
            }}
          >
            Cancel
          </button>
        </>
      ) : (
        <button type="button" className="btn small" onClick={signIn}>
          <LogIn size={14} aria-hidden /> Sign in with Plex
        </button>
      )}
      {result && (
        <span className={result.ok ? 'connection-ok' : 'connection-failed'} role="status">
          {result.text}
        </span>
      )}
    </div>
  )
}

interface PlexTestProps {
  plex: Draft['plex']
  onProblems: (p: Problems) => void
  /** Called with the household found. */
  onMembers: (members: Member[]) => void
}

/** A button that tests the connection to Plex as typed, and tells how it
 *  went. */
function PlexTest({ plex, onProblems, onMembers }: PlexTestProps) {
  const [testing, setTesting] = useState(false)
  const what = JSON.stringify(plex)
  const [result, setResult] = useState<{ ok: boolean; text: string; for: string } | null>(null)

  const run = async () => {
    setTesting(true)
    setResult(null)
    try {
      const found = await testPlex(plex)
      onMembers(found.members)
      setResult({
        ok: true,
        text: `${found.name}, Plex ${found.version} · household: ${found.members.map((m) => m.name).join(', ')}`,
        for: what,
      })
    } catch (err) {
      const e = err as ApiError
      if (e.problems) onProblems(e.problems)
      setResult({ ok: false, text: e.problems ? Object.values(e.problems).join(' ') : e.message, for: what })
    } finally {
      setTesting(false)
    }
  }

  const shown = result?.for === what ? result : null
  return (
    <div className="connection">
      <button type="button" className="btn small" disabled={testing} onClick={run}>
        <PlugZap size={14} aria-hidden /> {testing ? 'Testing…' : 'Test the connection'}
      </button>
      {shown && (
        <span className={shown.ok ? 'connection-ok' : 'connection-failed'} role="status">
          {shown.text}
        </span>
      )}
    </div>
  )
}
