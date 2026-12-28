/* The activity log, as words.

   The vault keeps a log of what it was asked to do, how each act came out
   and how long it took (GET /api/activity, a page at a time, newest first).
   This is everything about an entry that is not drawing it — what to call
   it, how to say a duration, which page comes next — kept apart from React
   so it can be tested, and shared by the two pages that show the log: Vault
   settings and SAND Gallery's settings. */

/* How many entries one page carries. */
export const ACTIVITY_PAGE = 20

/* A duration, in the two largest units that say anything: "0.4 s", "42 s",
   "3 min 5 s", "2 h 10 min". */
export function tookText(ms) {
  const n = Math.max(0, Number(ms) || 0)
  if (n < 1000) return n < 100 ? `${Math.round(n)} ms` : `${(n / 1000).toFixed(1)} s`
  const s = Math.round(n / 1000)
  if (s < 60) return n < 10000 ? `${(n / 1000).toFixed(1)} s` : `${s} s`
  const m = Math.floor(s / 60)
  if (m < 60) return s % 60 ? `${m} min ${s % 60} s` : `${m} min`
  const h = Math.floor(m / 60)
  return m % 60 ? `${h} h ${m % 60} min` : `${h} h`
}

const files = (n) => `${n.toLocaleString()} ${n === 1 ? 'file' : 'files'}`
const parts = (n) => `${n.toLocaleString()} ${n === 1 ? 'part' : 'parts'}`

/* What each kind of act is called when it went through, and when it did
   not. An 'erase' is what a delete left a slow account to finish behind it:
   its count is of stored parts, not of files. */
const VERBS = {
  delete: ['Deleted', 'Delete of'],
  erase: ['Erased', 'Erasing'],
}

/* What an entry did, in a line: "Deleted /Photos/lake.jpg", "Deleted 46
   items", "Delete of 46 items stopped", "Erased 3 parts left with Drime". */
export function activityTitle(entry) {
  const what = entry?.what || 'something'
  const verb = VERBS[entry?.kind] || ['Finished', 'Work on']
  if (entry?.outcome === 'stopped') return `${verb[1]} ${what} stopped`
  if (entry?.outcome === 'failed') return `${verb[1]} ${what} failed`
  return `${verb[0]} ${what}`
}

/* What it came to: how much was done, out of how much when that differs. */
export function activityCount(entry) {
  const done = entry?.files || 0
  const of = entry?.of || 0
  const folders = entry?.folders || 0
  const things = entry?.kind === 'erase' ? parts : files
  let text = of > done ? `${done.toLocaleString()} of ${things(of)}` : things(done)
  if (folders > 0) text += `, ${folders.toLocaleString()} ${folders === 1 ? 'folder' : 'folders'}`
  return text
}

/* Which of the theme's tones an outcome is drawn in. */
export function activityTone(entry) {
  if (entry?.outcome === 'failed') return 'error'
  if (entry?.outcome === 'stopped') return 'warn'
  return entry?.notes?.length || entry?.notes_left_out ? 'warn' : 'success'
}

/* One account's share of an act: how many parts it was asked about, how long
   it took a part on average, and the longest it kept one waiting. */
export function accountLine(account) {
  const parts = account?.parts || 0
  const average = parts > 0 ? (account.total_ms || 0) / parts : 0
  let text = `${parts.toLocaleString()} ${parts === 1 ? 'part' : 'parts'} · ${tookText(average)} each`
  if (parts > 1) text += ` · slowest ${tookText(account.slowest_ms)}`
  if (account?.failed) text += ` · ${account.failed.toLocaleString()} not erased`
  return text
}

/* The account an act spent the longest waiting on, when it is worth naming:
   only when there was more than one to choose from and it cost real time. */
export function slowestAccount(entry) {
  const accounts = entry?.accounts || []
  if (accounts.length < 2) return null
  const [first] = [...accounts].sort((a, b) => (b.slowest_ms || 0) - (a.slowest_ms || 0))
  return (first.slowest_ms || 0) >= 1000 ? first : null
}

/* How many pages a log of `total` entries makes; never fewer than one. */
export function pageCount(total, limit = ACTIVITY_PAGE) {
  return Math.max(1, Math.ceil((total || 0) / limit))
}

/* The page an offset falls on, counted from one. */
export function pageOf(offset, limit = ACTIVITY_PAGE) {
  return Math.floor((offset || 0) / limit) + 1
}

/* When it happened, for somebody reading it today: the time for today, the
   day and time otherwise. `now` is given so this can be tested. */
export function whenText(iso, now = new Date()) {
  const at = new Date(iso)
  if (Number.isNaN(at.getTime())) return ''
  const time = at.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })
  if (at.toDateString() === now.toDateString()) return time
  const day = at.toLocaleDateString([], { day: 'numeric', month: 'short' })
  return `${day}, ${time}`
}
