import React, { useCallback, useEffect, useRef, useState } from 'react'
import { COLORS, FONT, IconButton } from './ui'
import { Icon } from './icons'
import { api } from './api'
import { drawable } from '../heic'
import { dayLabel, formatBytes } from './days'
import { PREVIEW_EDGE, scaled } from './preview'
import { REST, clamp, gesture, pinch, toggle, zoomAbout } from './zoom'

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
  return <img src={src} alt={item.name} draggable={false} onError={() => setError(`could not draw ${item.name}`)}
    style={{ maxWidth: '100%', maxHeight: '100%', objectFit: 'contain', display: 'block', userSelect: 'none', WebkitUserDrag: 'none' }} />
}

/* The stage a picture is looked at on: pinch or Ctrl-scroll to go closer,
   drag to move about once closer, double tap to go closer and back. At rest
   a sideways swipe steps to the next picture and a single tap is passed up,
   to show or hide what surrounds it. The arithmetic is in zoom.js. */
function Stage({ resetKey, zoomable, onTap, onStep, children }) {
  const box = useRef(null)
  const content = useRef(null)
  const [view, setView] = useState(REST)
  const state = useRef({ view: REST, pointers: new Map(), start: null, moved: false, lastTap: 0, tapTimer: null })

  // From the box's centre, which is where a view's offsets are measured from.
  const point = (e) => {
    const r = box.current.getBoundingClientRect()
    return { x: e.clientX - r.left - r.width / 2, y: e.clientY - r.top - r.height / 2 }
  }
  const apply = useCallback((next) => {
    const r = box.current.getBoundingClientRect()
    const el = content.current?.firstElementChild
    const scale = state.current.view.scale
    // The picture as drawn at rest: its box on screen, with the zoom taken out.
    const drawn = el ? el.getBoundingClientRect() : r
    const size = { width: drawn.width / scale, height: drawn.height / scale }
    const held = clamp(next, size, { width: r.width, height: r.height })
    state.current.view = held
    setView(held)
  }, [])

  useEffect(() => { state.current.view = REST; setView(REST) }, [resetKey])
  useEffect(() => () => clearTimeout(state.current.tapTimer), [])

  // Ctrl-scroll and trackpad pinch. Bound by hand: React's wheel is passive.
  useEffect(() => {
    const el = box.current
    if (!zoomable) return undefined
    const onWheel = (e) => {
      if (!e.ctrlKey && state.current.view.scale <= 1) return
      e.preventDefault()
      const v = state.current.view
      if (e.ctrlKey) apply(zoomAbout(v, v.scale * Math.exp(-e.deltaY / 200), point(e)))
      else apply({ ...v, x: v.x - e.deltaX, y: v.y - e.deltaY })
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
  }, [zoomable, apply])

  const down = (e) => {
    if (e.target.closest('video')) return // a film's own controls take its taps
    const s = state.current
    box.current.setPointerCapture?.(e.pointerId)
    s.pointers.set(e.pointerId, point(e))
    if (s.pointers.size === 1) { s.start = { ...point(e), at: e.timeStamp }; s.moved = false } else s.moved = true
  }
  const move = (e) => {
    const s = state.current
    const was = s.pointers.get(e.pointerId)
    if (!was) return
    const now = point(e)
    if (s.pointers.size >= 2 && zoomable) {
      const [a, b] = [...s.pointers.keys()]
      const other = s.pointers.get(e.pointerId === a ? b : a)
      apply(pinch(s.view, [was, other], [now, other]))
    } else if (s.view.scale > 1) {
      apply({ ...s.view, x: s.view.x + now.x - was.x, y: s.view.y + now.y - was.y })
    }
    s.pointers.set(e.pointerId, now)
  }
  const up = (e) => {
    const s = state.current
    if (!s.pointers.has(e.pointerId)) return
    const end = point(e)
    s.pointers.delete(e.pointerId)
    if (s.pointers.size > 0 || s.moved || !s.start) return
    const what = gesture(end.x - s.start.x, end.y - s.start.y, e.timeStamp - s.start.at)
    s.start = null
    if (what === 'tap') {
      if (zoomable && e.timeStamp - s.lastTap < 300) {
        clearTimeout(s.tapTimer)
        s.lastTap = 0
        apply(toggle(s.view, end))
        return
      }
      s.lastTap = e.timeStamp
      // Held a moment, in case a second tap makes it a double.
      clearTimeout(s.tapTimer)
      s.tapTimer = setTimeout(onTap, zoomable ? 260 : 0)
    } else if (what && s.view.scale <= 1.01) {
      onStep(what === 'newer' ? -1 : 1)
    }
  }
  const cancel = (e) => { state.current.pointers.delete(e.pointerId) }

  return (
    <div ref={box} onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={cancel}
      style={{ position: 'absolute', inset: 0, overflow: 'hidden', touchAction: 'none', background: '#000',
        cursor: view.scale > 1 ? 'grab' : 'default' }}>
      {/* No will-change here: it has the browser paint the picture once, at
          rest size, in squares, and stretch those when it is enlarged — soft,
          and with a line where each square meets the next. Left alone, the
          picture is painted again at the size it is being looked at. */}
      <div ref={content} style={{ position: 'absolute', inset: 0, display: 'flex', alignItems: 'center', justifyContent: 'center',
        transform: `translate(${view.x}px, ${view.y}px) scale(${view.scale})` }}>
        {children}
      </div>
    </div>
  )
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

/* One picture, and nothing else: it fills the window, edge to edge. A tap
   brings up what can be done with it and what is known about it — the albums
   it is in and where it lives in the vault — and another tap puts them away.
   A film starts with them showing, since its taps belong to its own controls. */
export default function Viewer({ items, index, albums, largeThumbs, wide, onClose, onStep, onAddToAlbum, onOpenAlbum, onDelete, version }) {
  const item = items[index]
  const [inAlbums, setInAlbums] = useState([])
  const [confirming, setConfirming] = useState(false)
  const [chrome, setChrome] = useState(!!item.video)

  useEffect(() => {
    let live = true
    setConfirming(false)
    if (item.video) setChrome(true)
    api.fileAlbums(item.id).then((r) => { if (live) setInAlbums(r.albums) }).catch(() => {})
    return () => { live = false }
  }, [item.id, item.video, version])

  // The viewer is a step in the browser's history, so Back — the phone's
  // button, a swipe from the edge, the browser's arrow — closes it and leaves
  // the timeline where it was.
  const closing = useRef(onClose)
  closing.current = onClose
  useEffect(() => {
    window.history.pushState({ sandViewer: true }, '')
    const onPop = () => closing.current()
    window.addEventListener('popstate', onPop)
    return () => {
      window.removeEventListener('popstate', onPop)
      // Closed some other way (a delete): take the step back out.
      if (window.history.state?.sandViewer) window.history.back()
    }
  }, [])
  const close = useCallback(() => window.history.back(), [])

  // In the Android app, full screen means the phone's own bars go too; they
  // come back with the details, and when the viewer closes.
  useEffect(() => {
    const phone = window.SandGalleryApp
    if (!phone?.immersive) return undefined
    phone.immersive(!chrome)
    return () => phone.immersive(false)
  }, [chrome])

  const step = useCallback((by) => onStep(by), [onStep])
  useEffect(() => {
    const onKey = (e) => {
      if (e.key === 'Escape') close()
      if (e.key === 'ArrowLeft') step(-1)
      if (e.key === 'ArrowRight') step(1)
      if (e.key === 'i' || e.key === ' ') setChrome((on) => !on)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [close, step])

  const taken = new Date(item.taken)
  const mine = albums.filter((a) => inAlbums.includes(a.id))
  const action = { flex: 1, display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', gap: '4px',
    minHeight: '56px', background: 'none', border: 0, color: COLORS.text, fontSize: '12px', textDecoration: 'none' }
  const veil = 'rgba(8, 11, 18, 0.88)'

  const actions = (
    <div style={{ display: 'flex', padding: '4px 8px', borderBottom: `1px solid ${COLORS.border}` }}>
      <button type="button" style={action} onClick={() => onAddToAlbum([item])}><Icon name="albums" />Add to album</button>
      <a style={action} href={api.contentURL(item.id)} download={item.name}><Icon name="down" />Save</a>
      {confirming ? (
        <button type="button" style={{ ...action, color: '#fca5a5' }} onClick={() => onDelete(item)}><Icon name="trash" />Delete from vault?</button>
      ) : (
        <button type="button" style={action} onClick={() => setConfirming(true)}><Icon name="trash" />Delete</button>
      )}
    </div>
  )

  const details = (
    <div style={{ padding: '18px', display: 'flex', flexDirection: 'column', gap: '16px', fontFamily: FONT.sans }}>
      <Row icon="link" label={mine.length ? `In ${mine.length} ${mine.length === 1 ? 'album' : 'albums'}` : 'Not in an album'}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px' }}>
          {mine.map((a) => <button key={a.id} type="button" style={chip} onClick={() => onOpenAlbum(a.id)}>{a.name}</button>)}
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
    <div role="dialog" aria-modal="true" aria-label={item.name} style={{ position: 'fixed', inset: 0, zIndex: 30, background: '#000',
      color: COLORS.text, fontFamily: FONT.sans, overflow: 'hidden' }}>
      {/* Beside the details on a wide window, so they never cover the picture. */}
      <div style={{ position: 'absolute', top: 0, left: 0, bottom: 0, right: chrome && wide ? '340px' : 0 }}>
        <Stage resetKey={item.id} zoomable={!item.video} onTap={() => setChrome((on) => !on)} onStep={step}>
          <Picture item={item} largeThumbs={largeThumbs} />
        </Stage>
      </div>

      {chrome && (
        <>
          <header style={{ position: 'absolute', top: 0, left: 0, right: wide ? '340px' : 0, display: 'flex', alignItems: 'center',
            minHeight: '56px', padding: 'env(safe-area-inset-top) 6px 0', background: veil }}>
            <IconButton icon="back" label="Back" onClick={close} />
            <div style={{ display: 'flex', flexDirection: 'column', flex: 1, minWidth: 0, paddingLeft: '4px' }}>
              <span style={{ fontSize: '15px', fontWeight: 650 }}>{dayLabel(taken)}</span>
              <span style={{ fontSize: '12px', color: COLORS.textDim }}>
                {taken.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })}
              </span>
            </div>
            <IconButton icon="back" label="Newer picture" onClick={() => step(-1)} disabled={index === 0} />
            <IconButton icon="next" label="Older picture" onClick={() => step(1)} disabled={index === items.length - 1} />
          </header>
          <aside aria-label="Details" style={wide
            ? { position: 'absolute', top: 0, right: 0, bottom: 0, width: '340px', overflowY: 'auto', background: COLORS.bg,
              borderLeft: `1px solid ${COLORS.border}` }
            : { position: 'absolute', left: 0, right: 0, bottom: 0, maxHeight: '55%', overflowY: 'auto', background: veil,
              borderTop: `1px solid ${COLORS.border}`, paddingBottom: 'env(safe-area-inset-bottom)' }}>
            {actions}
            {details}
          </aside>
        </>
      )}
    </div>
  )
}
