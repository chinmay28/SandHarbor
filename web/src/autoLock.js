/* The auto-lock timeout, as the settings page reads and writes it.

   The server speaks whole seconds and sends the range it will accept
   (internal/autolock: a minute to a day). The page offers a handful of
   lengths as chips and a field for anything else, typed in minutes or hours
   — nobody types 14400. This is the arithmetic between the two, kept apart
   from the dialog so it can be tested without one. */

const MINUTE = 60
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR

/* The lengths offered as chips. */
export const AUTO_LOCK_PRESETS = [
  5 * MINUTE, 15 * MINUTE, 30 * MINUTE, HOUR, 4 * HOUR, 12 * HOUR, DAY,
]

/* The chips the server would accept: a server whose range is narrower than
   the list is not offered what it will refuse. */
export function autoLockPresets(view) {
  if (!view) return []
  return AUTO_LOCK_PRESETS.filter((s) => s >= view.min_seconds && s <= view.max_seconds)
}

/* '30 minutes', '1 hour', '1 day', '1 hour 30 minutes', '30 days'. The
   server's own timeout can be longer than a day (--idle-timeout 720h), so
   this reads lengths the page could never set. */
export function formatAutoLock(seconds) {
  if (!Number.isFinite(seconds) || seconds <= 0) return ''
  const parts = []
  let rest = Math.round(seconds)
  for (const [size, name] of [[DAY, 'day'], [HOUR, 'hour'], [MINUTE, 'minute'], [1, 'second']]) {
    const n = Math.floor(rest / size)
    if (n > 0) parts.push(`${n} ${name}${n === 1 ? '' : 's'}`)
    rest -= n * size
  }
  return parts.join(' ')
}

/* The settings line: the length in effect, and whose it is when it is not
   the one chosen here. */
export function autoLockStatusLine(view) {
  if (!view) return null
  const length = formatAutoLock(view.idle_timeout_seconds)
  return view.custom ? length : `${length} · server default`
}

/* What was typed, in the unit beside it, as seconds — or null when it is not
   a length at all. Range is the server's to judge and autoLockProblem's to
   explain. */
export function autoLockFromInput(value, unit) {
  const text = String(value ?? '').trim()
  if (text === '') return null
  const n = Number(text)
  if (!Number.isFinite(n) || n <= 0) return null
  return Math.round(n * (unit === 'hours' ? HOUR : MINUTE))
}

/* A stored length back in the field: hours when it is a whole number of
   them, minutes otherwise. */
export function autoLockToInput(seconds) {
  if (!Number.isFinite(seconds) || seconds <= 0) return { value: '', unit: 'minutes' }
  if (seconds % HOUR === 0) return { value: String(seconds / HOUR), unit: 'hours' }
  return { value: String(Math.round((seconds / MINUTE) * 100) / 100), unit: 'minutes' }
}

/* Why a typed length cannot be saved, or null when it can. */
export function autoLockProblem(seconds, view) {
  if (seconds === null) return 'Type a length of time.'
  if (seconds < view.min_seconds) return `The shortest is ${formatAutoLock(view.min_seconds)}.`
  if (seconds > view.max_seconds) return `The longest is ${formatAutoLock(view.max_seconds)}.`
  return null
}
