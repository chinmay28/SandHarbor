import React, { useEffect, useState } from 'react'
import { COLORS, FONT } from '../theme'
import { api } from '../api'
import { Banner, Button, Input, Modal, Spinner } from './ui'

/* The folder photos are filed under.

   Two apps put pictures in the vault by date — SAND Gallery, and Immich's
   phone app and web page — and both file them under one folder, in a folder
   for the year and one inside it for the month. Which folder that is was
   only ever asked by SAND Gallery, the first time it was opened. Somebody
   who signed an Immich app in first was never asked at all: the first
   upload set the library up at /Photos, and the only way to see that, or to
   change it, was to install the other app.

   So it is the vault's setting, and this is where it is read and changed. It
   is one line of the gallery's own document (`upload_root`, which SAND
   Gallery's settings show as well), and saving it here is the same write: on
   a vault with no photo library it makes one in the folder named, and on one
   that has a library it moves where uploads go and adds the folder to the
   ones the timeline shows. Nothing already stored is moved either way. */

/* The month folder a picture taken now would land in. English whatever the
   page's language: it is the folder's name in the vault. */
function monthFolder(now = new Date()) {
  return `${now.getFullYear()}/${now.toLocaleString('en-US', { month: 'long' })}`
}

export function photoRootStatus(gallery) {
  if (!gallery) return '…'
  return gallery.configured ? gallery.root : `${gallery.root} · not set`
}

export default function PhotoRoot({ onClose, onChanged, zIndex }) {
  const [gallery, setGallery] = useState(null)
  const [folders, setFolders] = useState([])
  const [root, setRoot] = useState('')
  const [busy, setBusy] = useState(false)
  const [saved, setSaved] = useState(false)
  const [error, setError] = useState(null)

  useEffect(() => {
    api.gallery()
      .then((resp) => { setGallery(resp); setRoot(resp.root || '') })
      .catch((err) => setError(err.message))
    api.folders()
      .then((resp) => setFolders((resp?.folders || [])
        .map((f) => (typeof f === 'string' ? f : f.path))
        .filter((f) => f && !f.includes('/.sand-gallery'))))
      .catch(() => {})
  }, [])

  const clean = `/${root.trim().replace(/^\/+|\/+$/g, '')}`
  const dirty = gallery && (clean !== gallery.root || !gallery.configured)

  const save = async (e) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    setSaved(false)
    try {
      const resp = await api.setPhotoRoot(clean)
      setGallery(resp)
      setRoot(resp.root)
      setSaved(true)
      onChanged?.(resp)
    } catch (err) {
      setError(err.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal
      title="Photos folder"
      subtitle="Where SAND Gallery and Immich file new pictures"
      onClose={() => !busy && onClose()}
      width={520}
      zIndex={zIndex}
    >
      {error && <Banner tone="error" onDismiss={() => setError(null)}>{error}</Banner>}
      {!gallery && !error && <Spinner />}

      {gallery && (
        <form onSubmit={save}>
          {!gallery.configured && (
            <Banner tone="info">
              Nothing has chosen a folder yet. Until something does, the first picture an Immich app sends
              would set the library up at {gallery.root}.
            </Banner>
          )}

          <Input
            label="Photos folder"
            value={root}
            list="photo-root-folders"
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck="false"
            placeholder="/Photos"
            onChange={(e) => { setRoot(e.target.value); setSaved(false) }}
            help="A folder in the vault; it is made if it is not there. Both apps file each new picture under it by the year and month it was taken, and show everything in it by date. Changing it moves nothing already stored — the folders shown until now stay in the timeline."
          />
          <datalist id="photo-root-folders">
            {folders.map((f) => <option key={f} value={f} />)}
          </datalist>

          <p style={{
            margin: '0 0 14px', fontFamily: FONT.mono, fontSize: '11.5px', lineHeight: 1.7,
            color: COLORS.textDim, wordBreak: 'break-all',
          }}>
            {clean === '/' ? '' : clean}/<span style={{ color: COLORS.accentBright || COLORS.accent }}>{monthFolder()}</span>/IMG_0001.jpg
          </p>

          <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end', alignItems: 'center' }}>
            {saved && !dirty && (
              <span role="status" style={{ fontFamily: FONT.sans, fontSize: '12px', color: COLORS.success }}>Saved</span>
            )}
            <Button type="submit" variant="primary" disabled={busy || !root.trim() || !dirty}>
              {busy ? <><Spinner size={12} color={COLORS.bg} /> Saving…</> : 'Save'}
            </Button>
          </div>
        </form>
      )}
    </Modal>
  )
}
