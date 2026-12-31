import React, { useEffect, useRef, useState } from 'react'
import { COLORS, FONT } from '../theme'
import { api } from '../api'
import { useIsMobile } from '../hooks'
import { picksFromInput } from '../upload'
import { describeShared, sharingApp } from '../sharedIn'
import { Banner, Button, Modal, Spinner } from './ui'
import { Crumbs, FolderList, NewFolder } from './MoveToFolder'

/* Where something shared from another app goes.

   Inside the phone app, "SAND Vault" is in every other app's share sheet. What
   is sent to it could simply land in whichever folder was last open — but the
   person sharing a photo is looking at a gallery, not at the vault, and has no
   idea which folder that was. So the one question is asked here: which folder.
   It opens on the folder the vault was left in, since that is the likeliest
   answer, and any other is a walk through the same tree a move offers, with a
   new folder to be made on the way.

   Nothing has crossed into the page yet. Pressing the button asks the app for
   the files, which it gives the one way a web view hands a page real files:
   as the answer to a file picker (sharedIn.js). The picker is opened from
   inside the press, because a picker only opens for a press. What comes back
   goes to `onPicked` with the folder, and from there it is an upload like any
   other — this dialog chooses a folder and nothing else. */
export default function SaveShared({ share, path, vault = '', vaultLabel = '', canUpload = true, onPicked, onClose }) {
  const mobile = useIsMobile()

  const [folders, setFolders] = useState(null)
  const [dest, setDest] = useState(path)
  const [error, setError] = useState(null)
  const [creating, setCreating] = useState(false)
  // Between the press and the files arriving: the picker is the app's to
  // answer, and a second press would ask for files already handed over.
  const [taking, setTaking] = useState(false)
  const input = useRef(null)

  useEffect(() => {
    let live = true
    api.folders(vault)
      .then((resp) => { if (live) setFolders(resp.folders || ['/']) })
      .catch((err) => { if (live) setError(err.message) })
    return () => { live = false }
  }, [vault])

  /* The app answers the picker without showing one, so it never comes back
     empty unless the hand-over failed — an app too old to, or a press that
     came too long after the asking. Said, rather than leaving a button that
     did nothing. */
  useEffect(() => {
    const el = input.current
    if (!el) return undefined
    const onCancel = () => {
      setTaking(false)
      setError('The app did not hand the files over. Share them to SAND Vault again.')
    }
    el.addEventListener('cancel', onCancel)
    return () => el.removeEventListener('cancel', onCancel)
  }, [])

  const cancel = () => {
    if (taking) return
    sharingApp()?.dropShared?.(share.id)?.catch?.(() => {})
    onClose()
  }

  const take = async () => {
    const app = sharingApp()
    if (!app) return
    setTaking(true)
    setError(null)
    try {
      await app.takeShared(share.id)
      input.current?.click()
    } catch (err) {
      setTaking(false)
      setError(err.message)
    }
  }

  const received = (e) => {
    const picks = picksFromInput(e.target.files)
    e.target.value = ''
    setTaking(false)
    if (!picks.files.length) {
      setError('The app did not hand the files over. Share them to SAND Vault again.')
      return
    }
    onPicked(dest, picks)
  }

  const names = share.items.slice(0, 4).map((item) => item.name)
  const more = share.items.length - names.length
  const into = `${vault ? `${vaultLabel || 'Sub vault'}: ` : ''}${dest}`

  return (
    <Modal
      title="Save to the vault"
      subtitle={`${describeShared(share.items)} — shared from another app`}
      onClose={taking ? undefined : cancel}
      width={480}
    >
      {error && <Banner tone="error" onDismiss={() => setError(null)}>{error}</Banner>}
      {/* Said before the files are taken, not after: once taken they are no
          longer waiting in the app, and there would be nothing to try again
          with. */}
      {!canUpload && (
        <Banner tone="warn">
          Connect a cloud account first — there is nowhere to put the parts yet. Then share to
          SAND Vault again.
        </Banner>
      )}

      <p style={{
        margin: '0 0 12px',
        fontFamily: FONT.sans, fontSize: '12px', color: COLORS.textMuted, lineHeight: 1.6,
      }}>
        Choose the folder {share.items.length === 1 ? 'it goes' : 'they go'} in. Which clouds hold
        the parts is asked next, as for any upload.
      </p>

      <Crumbs path={dest} onNavigate={setDest} />

      <FolderList
        folders={folders}
        dest={dest}
        mobile={mobile}
        onNavigate={setDest}
        emptyText="No folders in here. Upload into it as it is, or make one below."
      />

      {creating ? (
        <NewFolder
          dest={dest}
          vault={vault}
          onCancel={() => setCreating(false)}
          onCreated={(made) => {
            setFolders((current) => [...(current || []), made].sort())
            setDest(made)
            setCreating(false)
          }}
        />
      ) : (
        <div style={{ marginBottom: '12px' }}>
          <Button size="sm" variant="ghost" onClick={() => setCreating(true)}>
            + New folder here
          </Button>
        </div>
      )}

      <div style={{
        padding: '11px 13px',
        background: COLORS.bg,
        border: `1px solid ${COLORS.border}`,
        borderRadius: '6px',
        fontFamily: FONT.mono, fontSize: '11px', color: COLORS.textDim, lineHeight: 1.7,
        wordBreak: 'break-all',
      }}>
        <div style={{ color: COLORS.text }}>{into}</div>
        {names.map((name, i) => (
          <div key={i} style={{ color: COLORS.textMuted }}>· {name}</div>
        ))}
        {more > 0 && <div style={{ color: COLORS.textMuted }}>· and {more} more</div>}
      </div>

      <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end', marginTop: '16px' }}>
        <Button type="button" variant="ghost" onClick={cancel} disabled={taking}>Cancel</Button>
        <Button
          type="button"
          variant="primary"
          onClick={take}
          disabled={taking || !canUpload}
          title={canUpload ? `Upload into ${dest}` : 'Connect a cloud account first'}
        >
          {taking ? <Spinner size={10} color={COLORS.bg} /> : null}↑ Upload here
        </Button>
      </div>

      {/* Never shown and never picked in: the app fills it. */}
      <input
        ref={input}
        type="file"
        multiple
        aria-label="Files shared from another app"
        style={{ display: 'none' }}
        onChange={received}
      />
    </Modal>
  )
}
