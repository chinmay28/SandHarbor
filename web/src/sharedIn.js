/* Files sent to the vault from another app, when this page is inside the
   SAND Vault phone app.

   On a phone, the way a file gets from one app to another is the share sheet.
   The Android app (apps/android) is in that sheet as "SAND Vault", and what is
   sent to it waits in the app until this page has asked which folder it goes
   in. Then the page opens a file picker, and the app answers it with those
   files — so they are ordinary picked files from there on, and the upload is
   the one this page already does: the clouds are chosen, what the folder
   already holds is skipped, a large file goes up in pieces.

   In a browser there is no app, and nothing here ever has anything to say. */

import { useCallback, useEffect, useState } from 'react'
import { formatBytes } from './theme.js'
import { nativeApp } from './nativeApp.js'

/* The app, if it is one that takes shares. An older app has window.sandApp
   without these, and is treated as a browser is. */
export function sharingApp(app = nativeApp()) {
  return app && typeof app.incoming === 'function' && typeof app.takeShared === 'function' ? app : null
}

/* What is waiting, in a line: one file by its name, several by their count,
   with the size when every sender gave one. */
export function describeShared(items = []) {
  if (!items.length) return 'Nothing'
  const sized = items.every((item) => item.size >= 0)
  const bytes = sized ? items.reduce((sum, item) => sum + item.size, 0) : 0
  const what = items.length === 1 ? items[0].name : `${items.length} files`
  return sized ? `${what}, ${formatBytes(bytes)}` : what
}

/* The share waiting in the app, or null. Asked for when the vault's files
   come on screen — a share that started the app, or arrived while the vault
   was locked, is found then — and again whenever the app says one arrived.
   `dismiss` forgets it here; whether the app forgets it too is the caller's
   to say, since a share that was taken is already gone from there. */
export function useSharedIn() {
  const [share, setShare] = useState(null)

  useEffect(() => {
    const app = sharingApp()
    if (!app) return undefined
    let live = true
    const ask = () => app.incoming()
      .then((waiting) => { if (live) setShare(waiting) })
      .catch(() => {})
    ask()
    const stop = typeof app.onShared === 'function' ? app.onShared(ask) : undefined
    return () => { live = false; stop?.() }
  }, [])

  const dismiss = useCallback(() => setShare(null), [])
  return [share, dismiss]
}
