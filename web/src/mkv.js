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
