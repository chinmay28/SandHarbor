/* What a filing by date says for itself, as the server runs it.

   The run is a job on the server (see api.dateFilingStart), and two places
   draw it: the strip above the file list while it goes, and the line it leaves
   there when it lands. Both read the same counts — {path, files, done, filed,
   unfiled, folders, removed, kept, notes, current, stopped} — and the
   sentences are here, apart from anything that draws, so they can be held to
   what they should say. */

const count = (n) => (n || 0).toLocaleString()
const plural = (n, one, many = `${one}s`) => `${count(n)} ${n === 1 ? one : many}`

/* The bar's sentence and how full it is, for a run going. The first moment has
   no denominator: the server is making the plan, and saying so beats a bar
   pretending to know. */
export function describeDateFiling(at, elapsed = '') {
  if (!at || !at.files) {
    return { label: 'Reading every file’s date…', detail: elapsed, fraction: null }
  }
  const parts = [`${count(at.done)} of ${plural(at.files, 'file')} filed`]
  if (at.current) parts.push(at.current)
  if (at.unfiled > 0) parts.push(`${count(at.unfiled)} left where ${at.unfiled === 1 ? 'it was' : 'they were'}`)
  if (elapsed) parts.push(elapsed)
  return {
    label: parts.join(' · '),
    detail: '',
    fraction: Math.min(1, at.done / at.files),
  }
}

/* The sentence a finished run comes to: what was filed first, then what was
   not and why, then what is left if it was stopped. `run` is the job as the
   server answers it — {result, error}. */
export function dateFilingOutcomeText(run) {
  if (run?.error) {
    return `Filing by date did not finish: ${run.error}. What it filed stays filed — filing again picks up exactly what is left.`
  }
  const r = run?.result
  if (!r) return 'Filing by date did not finish.'
  if (!r.files) return `Nothing in ${r.path} needed filing.`

  const parts = [
    `${plural(r.filed, 'file')} in ${r.path} filed by date`
      + (r.folders > 0 ? `, into ${plural(r.folders, 'new folder')}` : '') + '.',
  ]
  if (r.removed > 0) {
    parts.push(`${plural(r.removed, 'folder')} left holding nothing ${r.removed === 1 ? 'was' : 'were'} removed.`)
  }
  if (r.unfiled > 0) {
    parts.push(`${count(r.unfiled)} could not be filed and ${r.unfiled === 1 ? 'is where it was' : 'are where they were'}`
      + (r.notes?.length ? ` — ${r.notes[0]}.` : '.'))
  }
  if (r.kept > 0) {
    parts.push(`${plural(r.kept, 'folder')} could not be removed.`)
  }
  if (r.stopped) {
    const left = Math.max(0, r.files - r.done)
    parts.push(left > 0
      ? `Stopped with ${plural(left, 'file')} still to file — filing again picks up exactly what is left.`
      : 'Stopped before the emptied folders were cleared up — filing again finishes that.')
  }
  return parts.join(' ')
}

/* How the finished line is coloured. A stopped run is not a failure and not a
   success either; one that left files behind is worth a second look. */
export function dateFilingTone(run) {
  if (run?.error) return 'error'
  const r = run?.result
  if (r?.unfiled > 0 || r?.kept > 0) return 'warn'
  if (r?.stopped) return 'info'
  return 'success'
}

/* Whether the run changed what a page is showing. A run that failed part-way
   has no counts to go by and may have moved anything, so it counts. */
export function dateFilingChanged(run) {
  if (run?.error) return true
  const r = run?.result
  return (r?.filed || 0) + (r?.folders || 0) + (r?.removed || 0) > 0
}
