const sameYear = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' })
const otherYear = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' })
const timeOfDay = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' })

/** "18 Nov", or "18 Nov 2025" when not this year. */
export function formatDate(iso: string): string {
  const date = new Date(iso)
  return (date.getFullYear() === new Date().getFullYear() ? sameYear : otherYear).format(date)
}

/** "today at 09:00", "yesterday at 21:00", "tomorrow at 09:00" or
 *  "18 Nov at 09:00". */
export function formatWhen(iso: string): string {
  const date = new Date(iso)
  const days = Math.round((startOfDay(date) - startOfDay(new Date())) / 86_400_000)
  const day = days === 0 ? 'today' : days === -1 ? 'yesterday' : days === 1 ? 'tomorrow' : formatDate(iso)
  return `${day} at ${timeOfDay.format(date)}`
}

/** "just now", "5 minutes ago", "3 hours ago", or else as formatWhen. */
export function formatAgo(iso: string): string {
  const minutes = Math.floor((Date.now() - new Date(iso).getTime()) / 60_000)
  if (minutes < 1) return 'just now'
  if (minutes < 60) return plural(minutes, 'minute') + ' ago'
  if (minutes < 12 * 60) return plural(Math.floor(minutes / 60), 'hour') + ' ago'
  return formatWhen(iso)
}

function startOfDay(date: Date): number {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime()
}

export function plural(count: number, word: string, pluralWord = `${word}s`): string {
  return `${count.toLocaleString('en')} ${count === 1 ? word : pluralWord}`
}

/** "1h 48m", "2h" or "52m". */
export function formatLength(minutes: number): string {
  const h = Math.floor(minutes / 60)
  const m = minutes % 60
  if (h === 0) return `${m}m`
  return m === 0 ? `${h}h` : `${h}h ${m}m`
}

/** "161k", "1.2M" or "950": how many votes a rating averages. */
export function formatVotes(votes: number): string {
  if (votes >= 1_000_000) return `${(votes / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`
  if (votes >= 1000) return `${Math.round(votes / 1000)}k`
  return String(votes)
}

/** "A", "A and B", or "A, B and C". */
export function formatList(items: string[]): string {
  if (items.length <= 1) return items.join('')
  return `${items.slice(0, -1).join(', ')} and ${items[items.length - 1]}`
}
