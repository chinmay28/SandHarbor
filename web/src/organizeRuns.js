/* What the organizer's server jobs say for themselves.

   Filing a folder by date, flattening one, removing the empty folders under one
   and fixing its timestamps all run on the server (see api.dateFilingStart,
   api.flattenStart, api.pruneStart and api.timeFixStart), and two places draw
   each: the
   strip above the file list while it goes, and the line it leaves there when
   it lands. Both read the same counts — {path, files, done, moved, unmoved,
   folders, removed, kept, notes, current, stopped} — and the sentences are
   here, apart from anything that draws, so they can be held to what they
   should say. */

const count = (n) => (n || 0).toLocaleString()
const plural = (n, one, many = `${one}s`) => `${count(n)} ${n === 1 ? one : many}`

/* The bar's sentence and how full it is, for a run going. `past` is what a
   moved file has had done to it — "filed", "moved". The first moment has no
   denominator: the server is making the plan, and saying so beats a bar
   pretending to know. */
export function describeOrganizeRun(at, elapsed = '', past = 'moved') {
  if (!at || !at.files) {
    return { label: at?.current ? `${capital(at.current)}…` : 'Reading the folder…', detail: elapsed, fraction: null }
  }
  const parts = [`${count(at.done)} of ${plural(at.files, 'file')} ${past}`]
  if (at.current) parts.push(at.current)
  if (at.unmoved > 0) parts.push(`${count(at.unmoved)} left where ${at.unmoved === 1 ? 'it was' : 'they were'}`)
  if (elapsed) parts.push(elapsed)
  return {
    label: parts.join(' · '),
    detail: '',
    fraction: Math.min(1, at.done / at.files),
  }
}

const capital = (s) => s.charAt(0).toUpperCase() + s.slice(1)

/* What a finished filing by date came to: what was filed first, then what was
   not and why, then what is left if it was stopped. `run` is the job as the
   server answers it — {result, error}. */
export function dateFilingOutcomeText(run) {
  return outcome(run, {
    tool: 'Filing by date',
    again: 'filing again',
    nothing: (r) => `Nothing in ${r.path} needed filing.`,
    done: (r) => `${plural(r.moved, 'file')} in ${r.path} filed by date`
      + (r.folders > 0 ? `, into ${plural(r.folders, 'new folder')}` : '') + '.',
    left: 'still to file',
  })
}

/* What a finished flatten came to, the same way. A flatten with nothing to move
   is still a run when it was asked to clear up, and says what it removed. */
export function flattenOutcomeText(run) {
  return outcome(run, {
    tool: 'Flattening',
    again: 'flattening again',
    nothing: (r) => (r.removed > 0 ? '' : `Nothing in ${r.path} needed flattening.`),
    done: (r) => `${plural(r.moved, 'file')} in ${r.path} brought up`
      + (r.folders > 0 ? `, into ${plural(r.folders, 'new folder')}` : '') + '.',
    left: 'still to move',
  })
}

/* What removing the empty folders came to. It moves nothing, so its counts are
   only `removed` and `kept`, and it is one index write: a run either got to it
   or did not. */
export function pruneOutcomeText(run) {
  if (run?.error) {
    return `Removing the empty folders did not finish: ${run.error}. None of them was removed.`
  }
  const r = run?.result
  if (!r) return 'Removing the empty folders did not finish.'

  const parts = []
  if (r.removed > 0) {
    parts.push(`${plural(r.removed, 'empty folder')} under ${r.path} removed.`)
  } else if (r.stopped) {
    parts.push(`Stopped before any folder under ${r.path} was removed.`)
  } else if (!r.kept) {
    parts.push(`No folder under ${r.path} was empty any more.`)
  }
  if (r.kept > 0) {
    parts.push(`${plural(r.kept, 'folder')} had something in ${r.kept === 1 ? 'it' : 'them'} by then and ${r.kept === 1 ? 'was' : 'were'} left`
      + (r.notes?.length ? ` — ${r.notes[0]}.` : '.'))
  }
  return parts.join(' ')
}

/* The bar for removing empty folders, which has no count to fill: it finds the
   folders and removes them in the one write. */
export function describePrune(elapsed = '') {
  return { label: 'Removing the empty folders…', detail: elapsed, fraction: null }
}

/* The bar for fixing timestamps: files checked, out of the names set and the
   files opened, and the folder being read. */
export function describeTimeFix(at, elapsed = '') {
  if (!at || !at.files) {
    return { label: at?.current ? `${capital(at.current)}…` : 'Reading the folder…', detail: elapsed, fraction: null }
  }
  const parts = [`${count(at.done)} of ${plural(at.files, 'file')} checked`]
  if (at.current) parts.push(at.current)
  if (at.failed > 0) parts.push(`${count(at.failed)} could not be read`)
  if (elapsed) parts.push(elapsed)
  return { label: parts.join(' · '), detail: '', fraction: Math.min(1, at.done / at.files) }
}

/* What fixing timestamps came to: what was fixed, what was found right or
   carrying no date, what could not be read, and what is left if it stopped. */
export function timeFixOutcomeText(run) {
  if (run?.error) {
    return `Fixing timestamps did not finish: ${run.error}. What it fixed stays fixed — fixing again picks up what is left.`
  }
  const r = run?.result
  if (!r) return 'Fixing timestamps did not finish.'

  const parts = [r.fixed > 0
    ? `${plural(r.fixed, 'timestamp')} in ${r.path} fixed.`
    : `No timestamp in ${r.path} needed changing.`]
  if (r.settled > 0) {
    parts.push(`${count(r.settled)} already agreed with ${r.settled === 1 ? 'its' : 'their'} date.`)
  }
  if (r.undated > 0) {
    parts.push(`${count(r.undated)} carr${r.undated === 1 ? 'ies' : 'y'} no date inside and ${r.undated === 1 ? 'was' : 'were'} left alone.`)
  }
  if (r.failed > 0) {
    parts.push(`${count(r.failed)} could not be read` + (r.notes?.length ? ` — ${r.notes[0]}.` : '.'))
  }
  if (r.stopped) {
    const left = Math.max(0, r.files - r.done)
    if (left > 0) parts.push(`Stopped with ${plural(left, 'file')} still to check — fixing again picks up exactly what is left.`)
  }
  return parts.join(' ')
}

/* How the finished line is coloured, and whether the listing needs reading
   again: only when a date changed. */
export function timeFixTone(run) {
  if (run?.error) return 'error'
  const r = run?.result
  if (r?.failed > 0) return 'warn'
  if (r?.stopped) return 'info'
  return 'success'
}

export function timeFixChanged(run) {
  return !!run?.error || (run?.result?.fixed || 0) > 0
}

function outcome(run, say) {
  if (run?.error) {
    return `${say.tool} did not finish: ${run.error}. What it moved stays moved — ${say.again} picks up exactly what is left.`
  }
  const r = run?.result
  if (!r) return `${say.tool} did not finish.`

  const parts = []
  if (r.files) parts.push(say.done(r))
  else {
    const nothing = say.nothing(r)
    if (nothing) parts.push(nothing)
  }
  if (r.removed > 0) {
    parts.push(`${plural(r.removed, 'folder')} left holding nothing ${r.removed === 1 ? 'was' : 'were'} removed.`)
  }
  if (r.unmoved > 0) {
    parts.push(`${count(r.unmoved)} could not be moved and ${r.unmoved === 1 ? 'is where it was' : 'are where they were'}`
      + (r.notes?.length ? ` — ${r.notes[0]}.` : '.'))
  }
  if (r.kept > 0) {
    parts.push(`${plural(r.kept, 'folder')} could not be removed.`)
  }
  if (r.stopped) {
    const left = Math.max(0, r.files - r.done)
    parts.push(left > 0
      ? `Stopped with ${plural(left, 'file')} ${say.left} — ${say.again} picks up exactly what is left.`
      : `Stopped before the emptied folders were cleared up — ${say.again} finishes that.`)
  }
  return parts.join(' ')
}

/* How the finished line is coloured. A stopped run is not a failure and not a
   success either; one that left files or folders behind is worth a second
   look. */
export function organizeRunTone(run) {
  if (run?.error) return 'error'
  const r = run?.result
  if (r?.unmoved > 0 || r?.kept > 0) return 'warn'
  if (r?.stopped) return 'info'
  return 'success'
}

/* Whether the run changed what a page is showing. A run that failed part-way
   has no counts to go by and may have moved anything, so it counts. */
export function organizeRunChanged(run) {
  if (run?.error) return true
  const r = run?.result
  return (r?.moved || 0) + (r?.folders || 0) + (r?.removed || 0) > 0
}
