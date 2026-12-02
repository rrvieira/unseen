import { CircleAlert, Clock, Dices, Popcorn, RotateCw, Tags, Users } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { ApiError, fetchPicks, hide, suggest, unhide, type Member, type Pick, type Picks } from '../api'
import { formatAgo, formatLength, formatList, plural } from '../format'
import type { Notice } from '../notice'
import { MovieCard } from './MovieCard'
import { State } from './State'

/** The lengths to choose from, in minutes: 0 for any. */
const LENGTHS = [0, 90, 105, 120, 150]

/** How many genres show before "more": the most common. */
const TOP_GENRES = 10

/** How long the last suggestions' filters stay chosen: after that, the page
 *  starts from the defaults. */
const FILTERS_KEPT_MS = 12 * 60 * 60 * 1000

interface Filters {
  members: number[]
  genres: string[]
  maxMinutes: number
}

/** The filters to start with: those of the last suggestions while recent,
 *  or else the defaults. */
function initialFilters(p: Picks): Filters {
  const known = (ids: number[]) => ids.filter((id) => p.members.some((m) => m.id === id))
  const last = p.last
  if (last && Date.now() - new Date(last.at).getTime() < FILTERS_KEPT_MS && known(last.members).length > 0) {
    return {
      members: known(last.members),
      genres: last.genres.filter((g) => p.genres.some((x) => x.name === g)),
      maxMinutes: LENGTHS.includes(last.maxMinutes) ? last.maxMinutes : 0,
    }
  }
  return { members: known(p.defaultMembers), genres: [], maxMinutes: 0 }
}

function toggle<T>(list: T[], item: T): T[] {
  return list.includes(item) ? list.filter((x) => x !== item) : [...list, item]
}

interface Props {
  onNotice: (n: Notice) => void
}

/** Who is watching, what they feel like, and three movies none of them saw. */
export function PicksPage({ onNotice }: Props) {
  const [picks, setPicks] = useState<Picks | null>(null)
  const [error, setError] = useState<ApiError | null>(null)
  const [loads, setLoads] = useState(0)
  const [filters, setFilters] = useState<Filters>({ members: [], genres: [], maxMinutes: 0 })
  const [pick, setPick] = useState<Pick | null>(null)
  const [suggesting, setSuggesting] = useState(false)
  const [allGenres, setAllGenres] = useState(false)
  const [busy, setBusy] = useState<string | null>(null)
  const results = useRef<HTMLElement>(null)

  useEffect(() => {
    const ctrl = new AbortController()
    fetchPicks(ctrl.signal)
      .then((p) => {
        setPicks(p)
        setFilters(initialFilters(p))
        setPick(p.last ?? null)
        setError(null)
      })
      .catch((err: ApiError) => {
        if (!ctrl.signal.aborted) setError(err)
      })
    return () => ctrl.abort()
  }, [loads])

  // The library is read a few seconds after starting: until then, try
  // again.
  useEffect(() => {
    if (error?.status !== 409) return
    const timer = setTimeout(() => setLoads((n) => n + 1), 3000)
    return () => clearTimeout(timer)
  }, [error])

  if (!picks) {
    if (!error) return null
    const reading = error.status === 409
    return (
      <State
        icon={reading ? <RotateCw size={40} className="spin" /> : <CircleAlert size={40} />}
        title={reading ? 'Reading the library…' : 'Couldn’t load the page'}
      >
        <p>{reading ? 'It takes a few seconds, the first time.' : error.message}</p>
        {!reading && (
          <div className="state-actions">
            <button type="button" className="btn" onClick={() => setLoads((n) => n + 1)}>
              <RotateCw size={16} aria-hidden /> Retry
            </button>
          </div>
        )}
      </State>
    )
  }

  const run = async () => {
    setSuggesting(true)
    try {
      const p = await suggest(filters)
      setPick(p)
      requestAnimationFrame(() => results.current?.scrollIntoView({ behavior: 'smooth', block: 'start' }))
    } catch (err) {
      onNotice({ text: `Couldn’t suggest: ${(err as ApiError).message}`, failed: true })
    } finally {
      setSuggesting(false)
    }
  }

  const setHidden = async (key: string, hidden: boolean) => {
    setBusy(key)
    try {
      await (hidden ? hide(key) : unhide(key))
      setPick((p) => p && { ...p, movies: p.movies.map((m) => (m.key === key ? { ...m, hidden } : m)) })
    } catch (err) {
      onNotice({ text: `Couldn’t ${hidden ? 'hide' : 'unhide'} it: ${(err as ApiError).message}`, failed: true })
    } finally {
      setBusy(null)
    }
  }

  const byCount = [...picks.genres].sort((a, b) => b.movies - a.movies || a.name.localeCompare(b.name))
  const top = new Set(byCount.slice(0, TOP_GENRES).map((g) => g.name))
  const shownGenres = picks.genres.filter((g) => allGenres || top.has(g.name) || filters.genres.includes(g.name))
  const hiddenGenres = picks.genres.length - shownGenres.length
  const shown = pick && pick.movies.length > 0 ? pick : null

  return (
    <>
      <section className="filters" aria-label="What to suggest">
        <fieldset className="filter">
          <legend>
            <Users size={15} aria-hidden /> Who’s watching
          </legend>
          <div className="chips">
            {picks.members.map((m) => (
              <button
                key={m.id}
                type="button"
                className="chip"
                aria-pressed={filters.members.includes(m.id)}
                onClick={() => {
                  const members = toggle(filters.members, m.id)
                  // Someone is always watching.
                  if (members.length > 0) setFilters({ ...filters, members })
                }}
              >
                {m.name}
              </button>
            ))}
          </div>
        </fieldset>

        <fieldset className="filter">
          <legend>
            <Tags size={15} aria-hidden /> Genres
          </legend>
          <div className="chips">
            <button
              type="button"
              className="chip"
              aria-pressed={filters.genres.length === 0}
              onClick={() => setFilters({ ...filters, genres: [] })}
            >
              Any
            </button>
            {shownGenres.map((g) => (
              <button
                key={g.name}
                type="button"
                className="chip"
                aria-pressed={filters.genres.includes(g.name)}
                onClick={() => setFilters({ ...filters, genres: toggle(filters.genres, g.name) })}
              >
                {g.name}
              </button>
            ))}
            {(hiddenGenres > 0 || allGenres) && (
              <button type="button" className="chip more" onClick={() => setAllGenres(!allGenres)}>
                {allGenres ? 'Fewer' : `${hiddenGenres} more`}
              </button>
            )}
          </div>
        </fieldset>

        <fieldset className="filter">
          <legend>
            <Clock size={15} aria-hidden /> Length
          </legend>
          <div className="chips">
            {LENGTHS.map((n) => (
              <button
                key={n}
                type="button"
                className="chip"
                aria-pressed={filters.maxMinutes === n}
                onClick={() => setFilters({ ...filters, maxMinutes: n })}
              >
                {n === 0 ? 'Any' : `Up to ${formatLength(n)}`}
              </button>
            ))}
          </div>
        </fieldset>

        <div className="suggest-bar">
          <button type="button" className="btn primary large" disabled={suggesting} onClick={run}>
            <Dices size={18} className={suggesting ? 'spin' : undefined} aria-hidden />
            {shown ? '3 others' : 'Suggest 3 movies'}
          </button>
          {filters.genres.length > 1 && <span className="suggest-note">Movies of any of the genres chosen.</span>}
        </div>
      </section>

      {pick && (
        <section ref={results} className="results" aria-label="Suggestions" style={{ scrollMarginTop: 72 }}>
          {shown ? (
            <>
              <p className="pick-caption">{caption(pick, picks.members, picks.cooldownDays)}</p>
              <div className="movies">
                {shown.movies.map((m) => (
                  <MovieCard
                    key={m.key}
                    movie={m}
                    busy={busy === m.key}
                    onHide={() => setHidden(m.key, true)}
                    onUnhide={() => setHidden(m.key, false)}
                  />
                ))}
              </div>
            </>
          ) : (
            <State icon={<Popcorn size={40} />} title="Nothing to suggest">
              <p>
                {pick.matching === 0
                  ? 'No unseen movie matches: try other genres, or a longer length.'
                  : 'The movies suggested are no longer in the library.'}
              </p>
            </State>
          )}
        </section>
      )}
    </>
  )
}

/** What the suggestions were for, and from how many. */
function caption(p: Pick, members: Member[], cooldownDays: number): string {
  const names = p.members.map((id) => members.find((m) => m.id === id)?.name ?? 'someone gone')
  const what = [
    p.genres.length > 0 ? p.genres.join(' or ') : '',
    p.maxMinutes > 0 ? `up to ${formatLength(p.maxMinutes)}` : '',
  ].filter(Boolean)
  const unseen = p.matching === 1 ? '1 unseen movie matches' : `${plural(p.matching, 'unseen movie')} match`
  let text = `Suggested ${formatAgo(p.at)} for ${formatList(names)}${what.length > 0 ? ` · ${what.join(' · ')}` : ''}. ${unseen}.`
  if (p.repeated > 0) {
    text += ` ${p.repeated === 1 ? 'One was' : `${p.repeated} were`} suggested in the last ${plural(cooldownDays, 'day')} already: too few others match.`
  }
  return text
}
