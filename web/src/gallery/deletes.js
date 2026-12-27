/* Deletes the gallery has handed to the vault, as seen from the page.

   A delete is a run on the machine (POST /api/gallery/delete answers with
   one): it erases a few pictures abreast, goes on whether or not this page
   is open, and can be stopped. Everything here is about a run — how far it
   is, how it ended, and following it to its end — and none of it touches the
   page, so it is tested without one. */

/* How often a running delete is asked how far it has got. */
export const POLL_MS = 400

/* How many polls in a row may fail before the page stops asking. The delete
   itself is unaffected: it is the machine's, not the page's. */
const MAX_FAILED_POLLS = 8

const count = (n) => `${n.toLocaleString()} ${n === 1 ? 'picture' : 'pictures'}`

/* How far a run is, from 0 to 1. */
export function fraction(run) {
  const { done = 0, total = 0 } = run?.at || {}
  return total > 0 ? Math.min(done / total, 1) : 0
}

/* A run that has been asked for and not yet answered: what the page shows
   from the tap until the vault says which run it is, so that the tap is
   seen to have landed however long the answer takes. */
export function startingRun(total) {
  return { starting: true, at: { done: 0, total } }
}

/* What a run is doing, in a line. */
export function progressText(run, stopping = false) {
  const { done = 0, total = 0 } = run?.at || {}
  if (run?.starting) return `Starting to delete ${count(total)}…`
  if (stopping) return 'Stopping…'
  if (run?.waiting) return `Waiting to delete ${count(total)}`
  return `Deleting ${count(total)} · ${done.toLocaleString()} done`
}

/* What a finished run came to, in a line. `run` is null when the vault no
   longer knows of it — restarted, most often. */
export function outcomeText(run) {
  if (!run) return 'The delete was interrupted. Anything it had not reached is still here.'
  const deleted = run.report?.deleted || 0
  const total = run.at?.total || deleted
  if (run.error) return `${deleted} of ${total} deleted, then it failed: ${run.error}`
  if (run.cancelled) return `Stopped: ${deleted} of ${total} deleted, the rest are still here`
  const left = run.report?.warnings?.length || 0
  return `${count(deleted)} deleted${left ? `, ${left} ${left === 1 ? 'part' : 'parts'} left behind on a cloud` : ''}`
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

/* Follow a run to its end. `list` answers with the vault's runs; `onProgress`
   is given the run each time it is read; `halt(err)` is asked about a failed
   poll and stops the following by answering true (the vault has locked).
   Resolves with the finished run, with null if the vault forgot it, or with
   undefined if the following was halted or gave up. */
export async function followRun(id, { list, onProgress = () => {}, halt = () => false, wait = sleep, interval = POLL_MS }) {
  let failed = 0
  for (;;) {
    let runs
    try {
      runs = (await list()).runs || []
      failed = 0
    } catch (err) {
      if (halt(err) || ++failed >= MAX_FAILED_POLLS) return undefined
      await wait(interval)
      continue
    }
    const run = runs.find((r) => r.id === id)
    if (!run) return null
    onProgress(run)
    if (run.done) return run
    await wait(interval)
  }
}
