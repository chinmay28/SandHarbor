/* What converting a film to MKV says for itself.

   The server converts two things (internal/server/disc_mkv.go): the film
   inside a Blu-ray disc image, which leaves the image as it was and puts an
   MKV beside it, and a film kept as a transport stream — a ".ts" — whose MKV
   takes its place. One runs at a time, with the rest in a queue behind.
   Three places draw it: the dialog that starts one, the strip over the file
   list that follows it, and the line the strip leaves when it lands. The
   sentences are here, apart from anything that draws, so they can be held
   to what they should say. */
import { formatBytes, isDiscImage } from './theme.js'

/* The name the server will give the new file: the file's own, as an MKV. */
export function mkvNameFor(name = '') {
  return name.replace(/\.[^./]+$/, '') + '.mkv'
}

const leaf = (path = '') => path.split('/').pop()

/* A running conversion in words, for the dialog's bar and for the strip over
   the file list that carries it once the dialog is closed (BackgroundRuns). */
export function describeMkv(at, elapsed) {
  if (!at) return { label: 'Starting…', detail: elapsed, fraction: null }
  const label = at.stage === 'storing'
    ? `Storing ${at.name}…`
    : isDiscImage(at.file) ? 'Reading the film out of the disc image…' : 'Reading the film out of the stream…'
  if (!(at.total > 0)) return { label, detail: elapsed, fraction: null }
  return {
    label,
    detail: `${formatBytes(at.done)} of ${formatBytes(at.total)}` + (elapsed ? ` · ${elapsed}` : ''),
    fraction: Math.min(1, at.done / at.total),
  }
}

const tracksOf = (r) => `${r.video} video, ${r.audio} audio and ${r.subtitles} subtitle tracks`
const folderOf = (dir) => (dir === '/' ? 'the top folder' : dir)

/* What a finished conversion came to, in a sentence. */
export function mkvOutcomeText(run) {
  if (run.error) {
    return /was stopped/i.test(run.error)
      ? 'Converting to MKV was stopped. Nothing was kept.'
      : `Converting to MKV did not finish: ${run.error}`
  }
  const r = run.result
  if (!r) return 'Converting to MKV was stopped. Nothing was kept.'
  const what = `${formatBytes(r.size)}, with ${tracksOf(r)}`
  if (!r.stream) {
    return `${r.name} is in ${folderOf(r.dir)}, beside the disc image it was made from: ${what}.`
  }
  if (r.replaced) {
    return `${r.name} has taken the place of the stream it was made from, in ${folderOf(r.dir)}: ${what}.`
  }
  return `${r.name} is in ${folderOf(r.dir)}: ${what}. ${r.kept || 'The stream it was made from was kept.'}`
}

/* A file's place in the queue, counting from one, or nought when it is not
   waiting. */
export function mkvQueuePlace(status, id) {
  return (status?.queue || []).findIndex((w) => w.id === id) + 1
}

/* "2 more waiting" — what is behind the run going, for the strip and the
   dialog; empty when nothing is. */
export function mkvWaitingText(status) {
  const n = (status?.queue || []).length
  return n === 0 ? '' : `${n} more waiting`
}

/* One line for one of the last conversions, and the tone to draw it in. */
export function mkvRecentLine(o) {
  const name = leaf(o.file)
  const auto = o.auto ? ' (on arrival)' : ''
  if (o.error) {
    return /was stopped/i.test(o.error)
      ? { tone: 'info', text: `${name}${auto}: stopped.` }
      : { tone: 'error', text: `${name}${auto}: ${o.error}` }
  }
  if (o.replaced) return { tone: 'success', text: `${name}${auto}: now ${o.name}.` }
  if (o.kept) return { tone: 'warn', text: `${name}${auto}: ${o.name} made. ${o.kept}` }
  return { tone: 'success', text: `${name}${auto}: ${o.name} made beside it.` }
}

/* --- A whole folder ---------------------------------------------------- */

const streams = (n) => `${n} transport stream${n === 1 ? '' : 's'}`

/* Whether the organizer's menu should offer converting a folder, and what
   the row says either way. `plan` is api.folderMkvPlan's answer — null while
   it is being asked, and undefined-safe when asking failed. The row is off
   until there is an answer, off on a machine with no ffmpeg, and off for a
   folder with no stream in it or under it. */
export function folderMkvRow(plan) {
  if (!plan) return { disabled: true, hint: 'Looking for transport streams (.ts films) here…' }
  if (!plan.available) {
    return { disabled: true, hint: plan.reason || 'This machine cannot convert films to MKV.' }
  }
  const here = plan.here?.streams || 0
  const all = plan.all?.streams || 0
  if (all === 0) {
    return {
      disabled: true,
      hint: (plan.all?.taken || 0) > 0
        ? 'Every transport stream here already has its MKV beside it'
        : 'No transport streams (.ts films) in this folder or below it',
    }
  }
  const where = here === all
    ? 'in this folder'
    : here === 0 ? 'in the folders below' : `here and below, ${here} of them in this folder`
  return {
    disabled: false,
    hint: `${streams(all)} ${where} — each rewritten as an MKV that seeks and plays anywhere, one after another in the background`,
  }
}

/* What the dialog's button would take on: the folder's own streams, or with
   `deep` those in the folders below as well. */
export function folderMkvCount(plan, deep) {
  return (deep ? plan?.all : plan?.here) || { streams: 0, bytes: 0, taken: 0 }
}

/* Whether the dialog has a choice to offer at all: only when the folders
   below hold streams this one does not. With none here, below is all there
   is and the choice is made. */
export function folderMkvDeepChoice(plan) {
  const here = plan?.here?.streams || 0
  const all = plan?.all?.streams || 0
  return { offered: here > 0 && all > here, forced: here === 0 && all > 0 }
}
