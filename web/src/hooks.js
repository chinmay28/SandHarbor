import { useCallback, useEffect, useState } from 'react'
import { api } from './api'
import { keepScreenAwake } from './wakelock'

/* Every style in this app is inline, so there is no stylesheet to hang an
   @media block off. Layout that has to change shape on a phone — the two-pane
   split, the file table's fixed columns — branches on this instead. Anything
   that only needs a different number (padding, font size) stays in CSS. */
export function useMediaQuery(query) {
  const [matches, setMatches] = useState(
    () => typeof window !== 'undefined' && window.matchMedia(query).matches,
  )

  useEffect(() => {
    const mql = window.matchMedia(query)
    const onChange = (e) => setMatches(e.matches)
    // The query can change between renders, and the viewport can have moved
    // since the initial state was computed.
    setMatches(mql.matches)

    // Safari only grew addEventListener on MediaQueryList in 14.
    if (mql.addEventListener) mql.addEventListener('change', onChange)
    else mql.addListener(onChange)

    return () => {
      if (mql.removeEventListener) mql.removeEventListener('change', onChange)
      else mql.removeListener(onChange)
    }
  }, [query])

  return matches
}

/* How long a finished stray-parts scan is taken as the answer when the panel
   opens, rather than being run again. A page that was closed mid-scan and
   comes back wants the result it was waiting on, not a second listing of
   every cloud; a page opened an hour later wants to know what is true now. */
export const STRAY_SCAN_FRESH_MS = 15 * 60 * 1000

/* The stray-parts scan, as a page sees it: the run that is going, or the last
   one that ran, polled while it is going.

   The scan lives on the server rather than in a request (see
   api.strayScanStart), so this is a view of it and nothing more. `status` is
   null until the server has been asked once, then whatever it answered — an
   empty run when nothing has been asked since the vault was unlocked. It is
   re-asked every 800ms while `status.running`, and left standing once it is
   not. `start` begins a scan or joins the one already going; `refresh` asks
   again without starting anything. Failures of the polling itself are kept
   quiet — the scan reports its own in `status.error`, and a missed poll is
   answered by the next one. */
export function useStrayScan() {
  return useServerJob(api.strayScanStatus, api.strayScanStart, 'sand:stray-scan')
}

/* The reattach, as a page sees it — the same view as useStrayScan, of the
   repair that records mislaid parts back (see api.reattachStart). `start`
   takes {providerId}. */
export function useReattach() {
  return useServerJob(api.reattachStatus, api.reattachStart, 'sand:reattach')
}

/* The scan for parts a cloud should be holding and is not (see
   api.lostScanStart), and the run that puts them back (api.lostRestoreStart;
   `start` takes {providerIds}). */
export function useLostScan() {
  return useServerJob(api.lostScanStatus, api.lostScanStart, 'sand:lost-scan')
}

export function useLostRestore() {
  return useServerJob(api.lostRestoreStatus, api.lostRestoreStart, 'sand:lost-restore')
}

/* The orphan sweep, the same way (see api.sweepStart). `start` takes
   {targets}. */
export function useOrphanSweep() {
  return useServerJob(api.sweepStatus, api.sweepStart, 'sand:orphan-sweep')
}

/* The sweep of a folder for film details (see api.filmScanStart). `start`
   takes (path, {refresh, vault}). */
export function useFilmScan() {
  return useServerJob(api.filmScanStatus, api.filmScanStart, 'sand:film-scan')
}

/* Making a folder's missing thumbnails, on the server; see ThumbBackfill.jsx. */
export function useThumbMaking() {
  return useServerJob(api.thumbMakingStatus, api.thumbMakingStart, 'sand:thumb-making')
}

/* Filing a folder by date, on the server; see Organizer.jsx's ByDate.
   `start` takes (path, {grain, deep, prune, vault}). */
export function useDateFiling() {
  return useServerJob(api.dateFilingStatus, api.dateFilingStart, 'sand:date-filing')
}

/* Flattening a folder, on the server; see Organizer.jsx's Flatten. `start`
   takes (path, {keep, from, merge, prefix, prune, vault}). */
export function useFlattening() {
  return useServerJob(api.flattenStatus, api.flattenStart, 'sand:flattening')
}

/* Removing the empty folders under one, on the server; see Organizer.jsx's
   PruneEmpty. `start` takes (path, {vault}). */
export function usePruning() {
  return useServerJob(api.pruneStatus, api.pruneStart, 'sand:pruning')
}

/* Fixing a folder's timestamps, on the server; see Organizer.jsx's FixTimes.
   `start` takes (path, {deep, read, offset, vault}). */
export function useTimeFixing() {
  return useServerJob(api.timeFixStatus, api.timeFixStart, 'sand:time-fixing')
}

/* Converting a film to an MKV, on the server; see ConvertMkv.jsx. `start`
   takes the file's id. The status carries `available` as well — whether the
   server's machine has the ffmpeg it needs — and `queue`, the files waiting
   behind the run going.

   Two things make this one unlike the other jobs. Runs follow each other
   without anybody on the page starting them, out of the queue; so the page
   keeps asking while anything is waiting, or the moment between one run and
   the next would be taken for the end. And the server starts runs itself,
   when converting on arrival is on (`auto`); so a page that is watching
   nothing still asks now and then, to find the run a film's arrival began. */
const mkvWatching = {
  busy: (status) => (status?.queue?.length || 0) > 0,
  idleEvery: (status) => (status?.auto ? 15000 : 0),
}
export function useMkvConvert() {
  return useServerJob(api.mkvStatus, api.mkvStart, 'sand:mkv-convert', mkvWatching)
}

/* The same job, started for every transport stream in a folder at once; see
   Organizer.jsx's ConvertFolder. `start` takes (path, {deep, vault}). It is
   the same status on the same channel, so the strip over the file list picks
   the run up as it does one started from a single film. */
export function useFolderMkv() {
  return useServerJob(api.mkvStatus, api.folderMkvStart, 'sand:mkv-convert', mkvWatching)
}

/* A job the server runs apart from any request (see jobWatch on the server):
   `ask` answers its status, `begin` starts one or joins the one going. Both
   must be stable functions. `status` is null until the first answer, then
   whatever the server said — {id, running, scope, started_at, finished_at,
   progress, result, error}, or an empty run when nothing has been asked. It
   is re-asked every 800ms while running and left standing once it is not.
   `start(...args)` passes its arguments to `begin`, and resolves true when
   it started or joined a run. Failures of the polling
   itself are kept quiet; the job reports its own in `status.error`, and a
   failure to start is `error`.

   `channel` names a window event fired whenever one of the page's views
   starts a run, so every other view of the same job asks again and starts
   watching it — a strip over the file list hears about a run a dialog began,
   and goes on drawing it after the dialog is closed.

   `watching`, for a job that is more than one run at a time: `busy(status)`
   says there is more to come though nothing is running this instant, and the
   status goes on being asked as if something were; `idleEvery(status)` is how
   often, in milliseconds, to ask when nothing is going at all, for a job the
   server can start on its own — nought, the default, is never. It must be a
   stable object. */
const NOT_WATCHING = {}
function useServerJob(ask, begin, channel, watching = NOT_WATCHING) {
  const [status, setStatus] = useState(null)
  const [error, setError] = useState(null)

  const refresh = useCallback(async () => {
    try {
      setStatus(await ask())
    } catch (err) {
      setError(err.message)
    }
  }, [ask])

  const start = useCallback(async (...args) => {
    setError(null)
    try {
      setStatus(await begin(...args))
      window.dispatchEvent(new Event(channel))
      return true
    } catch (err) {
      setError(err.message)
      // Whatever is going on the server now is still worth showing — a
      // refused start is usually another run in the way.
      refresh()
      return false
    }
  }, [begin, refresh])

  useEffect(() => { refresh() }, [refresh])
  useEffect(() => {
    window.addEventListener(channel, refresh)
    return () => window.removeEventListener(channel, refresh)
  }, [channel, refresh])

  const running = !!status?.running || !!watching.busy?.(status)
  const runID = status?.id
  const idleEvery = running ? 0 : watching.idleEvery?.(status) || 0
  useEffect(() => {
    const every = running ? 800 : idleEvery
    if (!every) return undefined
    let live = true
    const poll = () => ask()
      .then((fresh) => { if (live) setStatus(fresh) })
      .catch(() => {})
    const timer = setInterval(poll, every)
    return () => { live = false; clearInterval(timer) }
  }, [ask, running, runID, idleEvery])

  return { status, error, start, refresh }
}

/* Where the two-pane layout gives up: a 286px sidebar plus a file table whose
   fixed columns already eat 480px leaves nothing for a filename below this. */
export const MOBILE_QUERY = '(max-width: 860px)'

export function useIsMobile() {
  return useMediaQuery(MOBILE_QUERY)
}

/* Keeps the screen from timing out while `active` is true — for an upload,
   which outlasts any screen's own timeout and dies with the machine when a
   laptop goes to sleep. Nothing is held once it is false again, or once the
   component is gone; see wakelock.js for what is and is not promised. */
export function useScreenAwake(active) {
  useEffect(() => {
    if (!active) return undefined
    return keepScreenAwake()
  }, [active])
}
