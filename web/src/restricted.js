/* Restricted files, the parts that are arithmetic rather than drawing: how
   long they have left open, how to say so, and what a row is allowed to
   offer. The component side is components/Restricted.jsx. */

/* How long restricted files may be left open unused, as offered when opening
   them. The server takes anything from a minute to a day; these are the
   choices worth a click. */
export const IDLE_CHOICES = [
  { minutes: 5, label: '5 minutes' },
  { minutes: 15, label: '15 minutes' },
  { minutes: 60, label: 'an hour' },
  { minutes: 240, label: '4 hours' },
]
export const DEFAULT_IDLE = 15

/* Seconds until restricted files close unless one is read, counted from when
   the status arrived rather than from the server's own clock, which this
   browser's need not agree with. Zero when they are closed. */
export function secondsLeft(status, fetchedAt, now) {
  if (!status?.open || !status.seconds_left) return 0
  return Math.max(0, status.seconds_left - Math.floor((now - fetchedAt) / 1000))
}

/* "12 min", "40 s", "1 h 5 min": short enough for a line in a list. */
export function formatLeft(seconds) {
  if (seconds <= 0) return 'closing'
  if (seconds < 60) return `${seconds} s`
  const minutes = Math.ceil(seconds / 60)
  if (minutes < 60) return `${minutes} min`
  const hours = Math.floor(minutes / 60)
  const rest = minutes % 60
  return rest ? `${hours} h ${rest} min` : `${hours} h`
}

/* Whether an error from the API is a restricted file refused for want of the
   restricted-files password: the cue to ask for it rather than to report. */
export function isRestrictedError(err) {
  return err?.code === 'RESTRICTED'
}

/* What a file's or folder's menu offers about restricting it.

   restricted: it is restricted, by its own mark or a folder above it.
   byFolder: a folder above it is restricted, so unmarking it alone would
        change nothing — the folder above is what to unmark.
   kind: 'file' or 'folder'.

   Answers null for nothing to offer, or { on, label, hint, disabled }. */
export function restrictAction({ restricted, byFolder, kind }) {
  const noun = kind === 'folder' ? 'folder' : 'file'
  if (!restricted) {
    return {
      on: true,
      label: `Restrict this ${noun}`,
      hint: kind === 'folder'
        ? 'Still listed, with everything in it — but nothing in it opens or shows a picture without the restricted-files password'
        : 'Still listed — but it does not open or show a picture without the restricted-files password',
      disabled: false,
    }
  }
  if (byFolder) {
    return {
      on: false,
      label: 'Restricted by its folder',
      hint: 'Unrestrict the folder it is in instead',
      disabled: true,
    }
  }
  return {
    on: false,
    label: `Unrestrict this ${noun}`,
    hint: kind === 'folder'
      ? 'It and everything in it open freely again — needs the restricted-files password'
      : 'It opens freely again — needs the restricted-files password',
    disabled: false,
  }
}

/* Whether they are open now: the server said so, and the time it gave has
   not run out since. */
export function isOpen(status, left) {
  return !!status?.open && left > 0
}

/* The line for the vault settings list: where they stand, and while they are
   open how long they have left unused. */
export function restrictedStatusLine(status, left = 0) {
  if (!status) return null
  if (!status.configured) return 'Not set'
  if (!status.open) return 'Closed'
  return left > 0 ? `Open · ${formatLeft(left)}` : 'Open now'
}

/* What the settings dialog says about them, and the one thing it offers to
   do about it: open them while they are closed, close them while they are
   open. */
export function restrictedSwitch(status, left) {
  if (isOpen(status, left)) {
    return {
      open: true,
      state: `Open — they close after ${formatLeft(left)} unused, or when the vault locks.`,
      action: 'Close them now',
    }
  }
  return {
    open: false,
    state: 'Closed — opening, downloading or streaming one asks for the password first.',
    action: 'Open them',
  }
}
