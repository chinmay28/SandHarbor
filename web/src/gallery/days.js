/* The timeline's arithmetic, kept apart from anything that draws: which day
   an item belongs to in the viewer's own time zone, what that day is called,
   and how tall a month is before its pictures have been asked for. */

const WEEKDAY = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']
const MONTH = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']
const MONTH_LONG = ['January', 'February', 'March', 'April', 'May', 'June', 'July',
  'August', 'September', 'October', 'November', 'December']

const pad = (n) => String(n).padStart(2, '0')

/* "2026-12-24" for a date, in local time. */
export function dayKey(date) {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
}

/* What a day is called: Today, Yesterday, "Sat 19 Dec", and the year once it
   is not this one. */
export function dayLabel(date, now = new Date()) {
  const key = dayKey(date)
  if (key === dayKey(now)) return 'Today'
  const yesterday = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1)
  if (key === dayKey(yesterday)) return 'Yesterday'
  const base = `${WEEKDAY[date.getDay()]} ${date.getDate()} ${MONTH[date.getMonth()]}`
  return date.getFullYear() === now.getFullYear() ? base : `${base} ${date.getFullYear()}`
}

/* "December 2026" for the server's month key "2026-12". */
export function monthLabel(key) {
  const [year, month] = key.split('-').map(Number)
  return `${MONTH_LONG[month - 1]} ${year}`
}

/* Groups items, already newest first, into days. Each item keeps its place
   in the list it came from as `index`, which is what the viewer steps by. */
export function groupByDay(items, now = new Date()) {
  const days = []
  items.forEach((item, index) => {
    const date = new Date(item.taken)
    const key = dayKey(date)
    let day = days[days.length - 1]
    if (!day || day.key !== key) {
      day = { key, label: dayLabel(date, now), items: [] }
      days.push(day)
    }
    day.items.push({ ...item, index })
  })
  return days
}

/* The years the timeline covers, newest first, each with the first month to
   scroll to. */
export function yearsOf(months) {
  const years = []
  for (const m of months) {
    const year = m.key.slice(0, 4)
    if (!years.length || years[years.length - 1].year !== year) years.push({ year, month: m.key })
  }
  return years
}

/* How tall a month will be once drawn, near enough to hold its place while
   it loads: one heading and its rows of square tiles. */
export function monthHeight(count, columns, tile, gap, heading) {
  const rows = Math.ceil(count / Math.max(1, columns))
  return heading + rows * tile + Math.max(0, rows - 1) * gap
}

/* How many columns fit a width, and how wide each tile then is. */
export function gridFor(width, target, gap) {
  const columns = Math.max(3, Math.floor((width + gap) / (target + gap)))
  const tile = Math.floor((width - (columns - 1) * gap) / columns)
  return { columns, tile }
}

/* "3.1 MB" */
export function formatBytes(n) {
  if (n < 1024) return `${n} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let v = n / 1024
  let i = 0
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++ }
  return `${v >= 100 ? Math.round(v) : v.toFixed(1)} ${units[i]}`
}

/* Minutes east of UTC, which is how the server is told the viewer's zone. */
export function zoneOffset(date = new Date()) {
  return -date.getTimezoneOffset()
}
