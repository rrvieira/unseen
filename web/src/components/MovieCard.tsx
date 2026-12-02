import { Clapperboard, EyeOff, Film, Play } from 'lucide-react'
import { useState } from 'react'
import type { Movie } from '../api'
import { formatLength, formatVotes } from '../format'

interface Props {
  movie: Movie
  /** Set while hiding or unhiding it. */
  busy: boolean
  onHide: () => void
  onUnhide: () => void
}

/** A movie suggested: its poster, with IMDb's rating, what it is, and the
 *  link that plays it on Plex. */
export function MovieCard({ movie, busy, onHide, onUnhide }: Props) {
  const [posterFailed, setPosterFailed] = useState(false)
  const [open, setOpen] = useState(false)
  const meta = [
    movie.minutes ? formatLength(movie.minutes) : '',
    movie.contentRating ?? '',
    movie.genres.slice(0, 3).join(', '),
  ].filter(Boolean)

  return (
    <article className={`movie${movie.hidden ? ' hidden' : ''}`} aria-label={movie.title}>
      <div className="movie-poster">
        {movie.posterUrl && !posterFailed ? (
          <img src={movie.posterUrl} alt="" loading="lazy" onError={() => setPosterFailed(true)} />
        ) : (
          <div className="missing" aria-hidden>
            <Clapperboard size={32} />
          </div>
        )}
        {movie.rating ? (
          <a
            className="imdb"
            href={movie.imdbUrl}
            target="_blank"
            rel="noreferrer"
            title={movie.votes ? `${movie.votes.toLocaleString('en')} votes on IMDb` : 'On IMDb'}
          >
            <span className="imdb-logo">IMDb</span>
            {movie.rating.toFixed(1)}
            {movie.votes ? <span className="votes">{formatVotes(movie.votes)}</span> : null}
          </a>
        ) : null}
      </div>
      <div className="movie-body">
        <h3 className="movie-title">
          {movie.title} {movie.year ? <span className="muted">({movie.year})</span> : null}
        </h3>
        {meta.length > 0 && (
          <p className="movie-meta">
            {meta.map((m) => (
              <span key={m}>{m}</span>
            ))}
          </p>
        )}
        {movie.collection && (
          <p className="movie-saga">
            <Film size={14} aria-hidden /> {movie.collection}
          </p>
        )}
        {movie.summary && (
          <button
            type="button"
            className={`movie-summary${open ? ' open' : ''}`}
            aria-expanded={open}
            title={open ? undefined : 'Read all'}
            onClick={() => setOpen(!open)}
          >
            {movie.summary}
          </button>
        )}
        <div className="movie-actions">
          {movie.hidden ? (
            <>
              <span className="muted">Won’t be suggested again.</span>
              <button type="button" className="link-btn" disabled={busy} onClick={onUnhide}>
                Undo
              </button>
            </>
          ) : (
            <>
              <a className="btn primary" href={movie.plexUrl} target="_blank" rel="noreferrer">
                <Play size={16} aria-hidden /> Watch on Plex
              </a>
              <button type="button" className="btn small" disabled={busy} onClick={onHide} title="Never suggest it again">
                <EyeOff size={14} aria-hidden /> Never
              </button>
            </>
          )}
        </div>
      </div>
    </article>
  )
}
