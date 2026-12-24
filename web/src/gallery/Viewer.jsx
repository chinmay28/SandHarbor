import React, { useCallback, useEffect, useState } from 'react'
import { COLORS, FONT, IconButton } from './ui'
import { Icon } from './icons'
import { api } from './api'
import { drawable } from '../heic'
import { dayLabel, formatBytes } from './days'
import { PREVIEW_EDGE, scaled } from './preview'

const isHeic = (name) => /\.(heic|heif)$/i.test(name)

/* The picture itself. A stored preview is shown at once where there is one;
   otherwise the original, decoded in the page when it is a HEIC the browser
   cannot draw. With larger thumbnails on, a picture opened without a preview
   gets one made and stored, so the next opening is quick on every device. */
function Picture({ item, largeThumbs }) {
  const [src, setSrc] = useState(null)
  const [error, setError] = useState('')

  useEffect(() => {
    let live = true
    let made = null
    setSrc(null); setError('')
    const show = (url) => { if (live) setSrc(url) }
    const original = async () => {
      if (!isHeic(item.name) && !largeThumbs) return show(api.contentURL(item.id))
      const resp = await fetch(api.contentURL(item.id), { credentials: 'same-origin' })
      if (!resp.ok) throw new Error(`could not open ${item.name}`)
      const blob = await resp.blob()
      made = URL.createObjectURL(await drawable(blob))
      show(made)
      if (largeThumbs) {
        const preview = await scaled(blob, PREVIEW_EDGE)
        if (preview) api.setPreview(item.id, preview).catch(() => {})
      }
      return undefined
    }
    const run = item.preview ? Promise.resolve(show(api.previewURL(item.id))) : original()
    run.catch((err) => { if (live) setError(err.message) })
    return () => { live = false; if (made) URL.revokeObjectURL(made) }
  }, [item, largeThumbs])

  if (error) return <p role="alert" style={{ color: '#fecaca', padding: '24px', textAlign: 'center' }}>{error}</p>
  if (item.video) {
    return <video key={item.id} src={api.contentURL(item.id)} controls playsInline
      style={{ maxWidth: '100%', maxHeight: '100%', background: '#000' }} />
  }
  if (!src) return <p style={{ color: COLORS.textDim }}>Opening…</p>
  return <img src={src} alt={item.name} onError={() => setError(`could not draw ${item.name}`)}
    style={{ maxWidth: '100%', maxHeight: '100%', objectFit: 'contain', display: 'block' }} />
}

function Row({ icon, label, children }) {
  return (
    <div style={{ display: 'flex', gap: '12px', alignItems: 'flex-start' }}>
      <span style={{ color: COLORS.textDim, marginTop: '2px' }}><Icon name={icon} size={20} /></span>
      <div style={{ display: 'flex', flexDirection: 'column', gap: '4px', minWidth: 0, flex: 1 }}>
        <span style={{ fontSize: '12px', color: COLORS.textDim }}>{label}</span>
        {children}
      </div>
    </div>
  )
}

const chip = {
  display: 'inline-flex', alignItems: 'center', gap: '6px', minHeight: '32px', padding: '0 12px', borderRadius: '16px',
  background: COLORS.surfaceRaised, border: `1px solid ${COLORS.borderBright}`, color: COLORS.text, fontSize: '13px',
}

/* One picture, full window: the picture, what can be done with it, and what
   is known about it — the albums it is in and where it lives in the vault. */
export default function Viewer({ items, index, albums, largeThumbs, wide, onClose, onStep, onAddToAlbum, onOpenAlbum, onDelete, version }) {
  const item = items[index]
  const [inAlbums, setInAlbums] = useState([])
  const [confirming, setConfirming] = useState(false)

  useEffect(() => {
    let live = true
    setConfirming(false)
    api.fileAlbums(item.id).then((r) => { if (live) setInAlbums(r.albums) }).catch(() => {})
    return () => { live = false }
  }, [item.id, version])

  const step = useCallback((by) => onStep(by), [onStep])
  useEffect(() => {
    const onKey = (e) => {
      if (e.key === 'Escape') onClose()
      if (e.key === 'ArrowLeft') step(-1)
      if (e.key === 'ArrowRight') step(1)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose, step])

  const taken = new Date(item.taken)
  const mine = albums.filter((a) => inAlbums.includes(a.id))
  const action = { flex: 1, display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', gap: '4px',
    minHeight: '56px', background: 'none', border: 0, color: COLORS.text, fontSize: '12px', textDecoration: 'none' }

  const details = (
    <div style={{ padding: '18px', display: 'flex', flexDirection: 'column', gap: '16px', fontFamily: FONT.sans }}>
      <Row icon="link" label={mine.length ? `In ${mine.length} ${mine.length === 1 ? 'album' : 'albums'}` : 'Not in an album'}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px' }}>
          {mine.map((a) => <button key={a.id} type="button" style={chip} onClick={() => onOpenAlbum(a.id)}>{a.name}</button>)}
          <button type="button" onClick={() => onAddToAlbum([item])}
            style={{ ...chip, borderStyle: 'dashed', color: COLORS.accentBright }}><Icon name="plus" size={14} />Add</button>
        </div>
      </Row>
      <Row icon="folder" label="Where it lives in the vault">
        <span style={{ fontFamily: FONT.mono, fontSize: '13px', wordBreak: 'break-all', lineHeight: 1.4 }}>
          {item.dir === '/' ? '' : item.dir}/{item.name}
        </span>
      </Row>
      <Row icon="photos" label="File">
        <span style={{ fontSize: '15px' }}>{formatBytes(item.size)}{item.video ? ' · video' : ''}</span>
      </Row>
    </div>
  )

  return (
    <div role="dialog" aria-modal="true" aria-label={item.name} style={{ position: 'fixed', inset: 0, zIndex: 30, background: COLORS.bg,
      color: COLORS.text, display: 'flex', flexDirection: wide ? 'row' : 'column', fontFamily: FONT.sans }}>
      <div style={{ flex: 1, minWidth: 0, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
        <header style={{ display: 'flex', alignItems: 'center', height: '56px', padding: '0 6px', flexShrink: 0 }}>
          <IconButton icon="back" label="Back" onClick={onClose} />
          <div style={{ display: 'flex', flexDirection: 'column', flex: 1, minWidth: 0, paddingLeft: '4px' }}>
            <span style={{ fontSize: '15px', fontWeight: 650 }}>{dayLabel(taken)}</span>
            <span style={{ fontSize: '12px', color: COLORS.textDim }}>
              {taken.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })}
            </span>
          </div>
          <IconButton icon="back" label="Newer picture" onClick={() => step(-1)} disabled={index === 0} />
          <IconButton icon="next" label="Older picture" onClick={() => step(1)} disabled={index === items.length - 1} />
        </header>
        <div style={{ flex: 1, minHeight: wide ? 0 : '240px', display: 'flex', alignItems: 'center', justifyContent: 'center', overflow: 'hidden', background: '#05070c' }}>
          <Picture item={item} largeThumbs={largeThumbs} />
        </div>
        <div style={{ display: 'flex', padding: '4px 8px', borderTop: `1px solid ${COLORS.border}`, flexShrink: 0 }}>
          <button type="button" style={action} onClick={() => onAddToAlbum([item])}><Icon name="albums" />Add to album</button>
          <a style={action} href={api.contentURL(item.id)} download={item.name}><Icon name="down" />Save</a>
          {confirming ? (
            <button type="button" style={{ ...action, color: '#fca5a5' }} onClick={() => onDelete(item)}><Icon name="trash" />Delete from vault?</button>
          ) : (
            <button type="button" style={action} onClick={() => setConfirming(true)}><Icon name="trash" />Delete</button>
          )}
        </div>
      </div>
      <aside style={{ width: wide ? '340px' : undefined, flexShrink: 0, overflowY: 'auto',
        borderLeft: wide ? `1px solid ${COLORS.border}` : 0, maxHeight: wide ? undefined : '40%' }}>
        {details}
      </aside>
    </div>
  )
}
