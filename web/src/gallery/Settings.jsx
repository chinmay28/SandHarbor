import React, { useEffect, useState } from 'react'
import { COLORS, FONT, Button, ErrorNote, Field, IconButton, inputStyle } from './ui'
import { Icon } from './icons'
import { api } from './api'
import ActivityList from '../components/ActivityList'

const heading = { margin: 0, fontSize: '12px', fontWeight: 650, letterSpacing: '0.08em', textTransform: 'uppercase', color: COLORS.textDim }
const card = { padding: '14px', borderRadius: '12px', background: COLORS.surface, border: `1px solid ${COLORS.border}`,
  display: 'flex', flexDirection: 'column', gap: '12px' }

/* The folder paths in the vault, for the inputs to suggest. */
function useFolders() {
  const [folders, setFolders] = useState([])
  useEffect(() => {
    api.folders().then((r) => setFolders((r?.folders || []).map((f) => (typeof f === 'string' ? f : f.path)).filter(Boolean))).catch(() => {})
  }, [])
  return folders
}

function FolderInput({ id, value, onChange, folders, placeholder }) {
  return (
    <>
      <input list={`${id}-list`} value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder}
        autoCapitalize="none" autoCorrect="off" spellCheck={false} style={{ ...inputStyle, fontFamily: FONT.mono, fontSize: '15px' }} />
      <datalist id={`${id}-list`}>{folders.filter((f) => !f.includes('/.sand-gallery')).map((f) => <option key={f} value={f} />)}</datalist>
    </>
  )
}

/* The first run: which folder holds the pictures. */
export function Setup({ onDone }) {
  const folders = useFolders()
  const [home, setHome] = useState('/Photos')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const submit = async (e) => {
    e.preventDefault()
    setBusy(true); setError('')
    try { onDone(await api.saveSettings({ home })) } catch (err) { setError(err.message); setBusy(false) }
  }
  return (
    <form onSubmit={submit} style={{ display: 'flex', flexDirection: 'column', gap: '18px' }}>
      <div>
        <h1 style={{ margin: 0, fontSize: '24px', fontWeight: 650, lineHeight: 1.2 }}>Where are your photos?</h1>
        <p style={{ margin: '8px 0 0', fontSize: '15px', lineHeight: 1.45, color: COLORS.textDim }}>
          Choose a folder in the vault. Gallery shows every picture in it and below it by date, files new uploads there,
          and keeps its albums in a small file inside it. Nothing already there is moved.</p>
      </div>
      <Field label="Photos folder" hint="It is made if it does not exist. More folders can be added in Settings.">
        <FolderInput id="home" value={home} onChange={setHome} folders={folders} placeholder="/Photos" />
      </Field>
      <ErrorNote>{error}</ErrorNote>
      <Button type="submit" primary disabled={busy || !home.trim()}>{busy ? 'Setting up…' : 'Continue'}</Button>
    </form>
  )
}

export default function Settings({ gallery, onSaved, onLock }) {
  const folders = useFolders()
  const [shown, setShown] = useState(gallery.settings.folders)
  const [adding, setAdding] = useState('')
  const [root, setRoot] = useState(gallery.settings.upload_root)
  const [large, setLarge] = useState(gallery.settings.large_thumbs)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const [busy, setBusy] = useState(false)

  // Inside the Android app the page is handed a bridge to the phone's own
  // screens; in a browser there is none, and this section is not drawn.
  const phone = typeof window !== 'undefined' ? window.SandGalleryApp : null

  const dirty = large !== gallery.settings.large_thumbs || root !== gallery.settings.upload_root ||
    shown.join('\n') !== gallery.settings.folders.join('\n')
  const now = new Date()
  /* The month in English whatever the page's language: it is the folder's
     name in the vault, which the server writes. */
  const month = `${now.getFullYear()}/${now.toLocaleString('en-US', { month: 'long' })}`

  const add = () => {
    const f = adding.trim()
    if (f && !shown.includes(f)) setShown([...shown, f.startsWith('/') ? f : `/${f}`])
    setAdding('')
  }
  const save = async () => {
    setBusy(true); setError(''); setSaved(false)
    try {
      onSaved(await api.saveSettings({ folders: shown, upload_root: root, large_thumbs: large }))
      setSaved(true)
    } catch (err) { setError(err.message) }
    setBusy(false)
  }

  return (
    <div style={{ padding: '4px 14px 32px', display: 'flex', flexDirection: 'column', gap: '18px', maxWidth: '640px' }}>
      <h2 style={heading}>Folders shown in the timeline</h2>
      <div style={card}>
        {shown.map((f) => (
          <div key={f} style={{ display: 'flex', alignItems: 'center', gap: '10px', minHeight: '44px' }}>
            <span style={{ color: COLORS.textDim }}><Icon name="folder" size={20} /></span>
            <span style={{ flex: 1, fontFamily: FONT.mono, fontSize: '14px', wordBreak: 'break-all' }}>{f}</span>
            <IconButton icon="close" label={`Stop showing ${f}`} disabled={shown.length === 1}
              onClick={() => setShown(shown.filter((x) => x !== f))} />
          </div>
        ))}
        <div style={{ display: 'flex', gap: '8px' }}>
          <div style={{ flex: 1 }}><FolderInput id="add" value={adding} onChange={setAdding} folders={folders} placeholder="Add a vault folder" /></div>
          <Button onClick={add} disabled={!adding.trim()}>Add</Button>
        </div>
      </div>

      <h2 style={heading}>New uploads</h2>
      <div style={card}>
        <Field label="Upload root" hint="Each new picture is filed in a folder for the year and month it was taken.">
          <FolderInput id="root" value={root} onChange={setRoot} folders={folders} placeholder="/Photos/Phone" />
        </Field>
        <p style={{ margin: 0, fontFamily: FONT.mono, fontSize: '12px', lineHeight: 1.7, color: COLORS.textDim, wordBreak: 'break-all' }}>
          {root.replace(/\/+$/, '') || ''}/<span style={{ color: COLORS.accentBright }}>{month}</span>/IMG_0001.jpg
        </p>
      </div>

      <h2 style={heading}>Thumbnails</h2>
      <div style={card}>
        <label style={{ display: 'flex', alignItems: 'center', gap: '12px', minHeight: '44px' }}>
          <span style={{ flex: 1, display: 'flex', flexDirection: 'column', gap: '4px' }}>
            <span style={{ fontSize: '15px' }}>Also keep larger thumbnails</span>
            <span style={{ fontSize: '12px', lineHeight: 1.45, color: COLORS.textDim }}>
              The grid always uses the vault's own 256px thumbnails, shared with SAND Vault. With this on, a 1600px
              copy of each picture is kept as well, so one opens quickly without fetching the original. They are made
              when a picture is uploaded or first opened, and use a little more of your storage.</span>
          </span>
          <input type="checkbox" role="switch" checked={large} onChange={(e) => setLarge(e.target.checked)}
            style={{ width: '22px', height: '22px', accentColor: COLORS.accentBright, flexShrink: 0 }} />
        </label>
      </div>

      <ErrorNote>{error}</ErrorNote>
      <div style={{ display: 'flex', gap: '10px', alignItems: 'center', flexWrap: 'wrap' }}>
        <Button primary onClick={save} disabled={busy || !dirty}>{busy ? 'Saving…' : 'Save changes'}</Button>
        {saved && !dirty && <span role="status" style={{ fontSize: '14px', color: COLORS.success }}>Saved</span>}
      </div>

      {phone && (
        <>
          <h2 style={heading}>This phone</h2>
          <div style={card}>
            <p style={{ margin: 0, fontSize: '14px', lineHeight: 1.45, color: COLORS.textDim }}>
              {phone.backupEnabled()
                ? 'New pictures on this phone are backed up to the vault automatically.'
                : 'Back this phone\'s camera roll and other folders up to the vault automatically, as pictures are taken.'}
            </p>
            <div style={{ display: 'flex', gap: '10px', flexWrap: 'wrap' }}>
              <Button onClick={() => phone.openBackup()}><Icon name="upload" size={18} />Backup settings</Button>
              <Button onClick={() => phone.changeVault()}>Connect to another vault</Button>
            </div>
          </div>
        </>
      )}

      <h2 style={heading}>Activity log</h2>
      <div style={card}>
        <p style={{ margin: 0, fontSize: '12px', lineHeight: 1.45, color: COLORS.textDim }}>
          What the vault was asked to delete, how it went and how long it took. Open an entry to see how long each
          storage account took to answer.</p>
        <ActivityList load={api.activity} clear={api.clearActivity} />
      </div>

      <h2 style={heading}>Vault</h2>
      <div style={card}>
        <div style={{ display: 'flex', alignItems: 'center', gap: '10px' }}>
          <span aria-hidden="true" style={{ width: '10px', height: '10px', borderRadius: '50%', background: COLORS.success }} />
          <span style={{ flex: 1, fontSize: '15px', wordBreak: 'break-all' }}>{window.location.host}</span>
        </div>
        <p style={{ margin: 0, fontSize: '12px', lineHeight: 1.45, color: COLORS.textDim }}>
          Albums and these settings are saved in the vault at{' '}
          <span style={{ fontFamily: FONT.mono, color: COLORS.text, wordBreak: 'break-all' }}>
            {gallery.home === '/' ? '' : gallery.home}/.sand-gallery/gallery.json</span>, so every device sees the same.</p>
        <div style={{ display: 'flex', gap: '10px', flexWrap: 'wrap' }}>
          <Button onClick={onLock}><Icon name="lock" size={18} />Lock the vault</Button>
          <a href="/" style={{ minHeight: '44px', display: 'inline-flex', alignItems: 'center', fontSize: '15px' }}>Open SAND Vault</a>
        </div>
      </div>
    </div>
  )
}
