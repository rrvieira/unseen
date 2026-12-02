import { CircleAlert, Eye, EyeOff, RotateCw } from 'lucide-react'
import { useEffect, useState } from 'react'
import { ApiError, fetchHidden, unhide, type HiddenMovie } from '../api'
import { formatDate } from '../format'
import type { Notice } from '../notice'
import { State } from './State'

/** The movies never to suggest, which can be suggested again from here. */
export function HiddenPage({ onNotice }: { onNotice: (n: Notice) => void }) {
  const [list, setList] = useState<HiddenMovie[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loads, setLoads] = useState(0)
  const [busy, setBusy] = useState<string | null>(null)

  useEffect(() => {
    const ctrl = new AbortController()
    fetchHidden(ctrl.signal)
      .then((l) => {
        setList(l)
        setError(null)
      })
      .catch((err: Error) => {
        if (!ctrl.signal.aborted) setError(err.message)
      })
    return () => ctrl.abort()
  }, [loads])

  if (!list) {
    return error ? (
      <State icon={<CircleAlert size={40} />} title="Couldn’t load the hidden movies">
        <p>{error}</p>
        <div className="state-actions">
          <button type="button" className="btn" onClick={() => setLoads((n) => n + 1)}>
            <RotateCw size={16} aria-hidden /> Retry
          </button>
        </div>
      </State>
    ) : null
  }
  if (list.length === 0) {
    return (
      <State icon={<EyeOff size={40} />} title="No hidden movies">
        <p>A movie you mark “Never” isn’t suggested again. It shows here, to let it be suggested again.</p>
      </State>
    )
  }

  const allow = async (h: HiddenMovie) => {
    setBusy(h.key)
    try {
      await unhide(h.key)
      setList((l) => l && l.filter((x) => x.key !== h.key))
      onNotice({ text: `${h.title} can be suggested again.` })
    } catch (err) {
      const e = err as ApiError
      if (e.status === 404) setList((l) => l && l.filter((x) => x.key !== h.key))
      else onNotice({ text: `Couldn’t change it: ${e.message}`, failed: true })
    } finally {
      setBusy(null)
    }
  }

  return (
    <section className="panel" aria-labelledby="hidden-title">
      <h2 id="hidden-title">
        <EyeOff size={16} aria-hidden /> Never suggested
      </h2>
      <ul className="rows">
        {list.map((h) => (
          <li key={h.key} className="row">
            <div className="row-text">
              <span className="row-title">
                {h.title} {h.year ? <span className="muted">({h.year})</span> : null}
              </span>
              <span className="muted small">Hidden on {formatDate(h.hiddenAt)}</span>
            </div>
            <button type="button" className="btn small" disabled={busy === h.key} onClick={() => allow(h)}>
              <Eye size={14} aria-hidden /> Suggest again
            </button>
          </li>
        ))}
      </ul>
    </section>
  )
}
