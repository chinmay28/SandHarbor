import React, { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { COLORS, FONT } from './ui'
import { Icon } from './icons'
import { api } from './api'
import { ensureThumb } from './preview'
import { groupByDay, gridFor } from './days'

const GAP = 2

/* The width of an element, kept current as the window changes. */
export function useWidth() {
  const ref = useRef(null)
  const [width, setWidth] = useState(0)
  useLayoutEffect(() => {
    if (!ref.current) return undefined
    const measure = () => setWidth(ref.current.clientWidth)
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(ref.current)
    return () => ro.disconnect()
  }, [])
  return [ref, width]
}

/* The grid a width gives: tiles near 128px on a phone, 180px on a desk. */
export function layoutFor(width) {
  return { ...gridFor(Math.max(width, 1), width >= 700 ? 180 : 120, GAP), gap: GAP }
}

/* One picture in the grid. With a selection under way a tap chooses it;
   otherwise a tap opens it. */
export function Tile({ item, size, selected, selecting, onOpen, onToggle }) {
  const [src, setSrc] = useState(item.thumb ? api.thumbURL(item.id) : null)
  const [failed, setFailed] = useState(false)
  const ref = useRef(null)

  // No stored thumbnail: draw one when the tile is first seen, and store it.
  useEffect(() => {
    if (src || item.video || !ref.current) return undefined
    let live = true
    const io = new IntersectionObserver((entries) => {
      if (!entries.some((e) => e.isIntersecting)) return
      io.disconnect()
      ensureThumb(item).then((url) => { if (live && url) setSrc(url) })
    }, { rootMargin: '200px' })
    io.observe(ref.current)
    return () => { live = false; io.disconnect() }
  }, [item, src])

  const label = `${selecting ? (selected ? 'Deselect' : 'Select') : 'Open'} ${item.name}`
  return (
    <div ref={ref} style={{ position: 'relative', width: `${size}px`, height: `${size}px`, background: COLORS.surfaceRaised }}>
      <button type="button" aria-label={label} aria-pressed={selecting ? selected : undefined}
        onClick={() => (selecting ? onToggle(item) : onOpen(item))}
        onContextMenu={(e) => { e.preventDefault(); onToggle(item) }}
        style={{ position: 'absolute', inset: 0, padding: selected ? '9px' : 0, border: 0, background: 'none', display: 'block', width: '100%', height: '100%' }}>
        {src && !failed ? (
          <img src={src} alt="" loading="lazy" decoding="async" onError={() => setFailed(true)}
            style={{ width: '100%', height: '100%', objectFit: 'cover', display: 'block', borderRadius: selected ? '8px' : 0 }} />
        ) : (
          <span style={{ width: '100%', height: '100%', display: 'flex', alignItems: 'center', justifyContent: 'center', color: COLORS.textMuted }}>
            <Icon name={item.video ? 'play' : 'photos'} size={28} />
          </span>
        )}
      </button>
      {item.video && (
        <span aria-hidden="true" style={{ position: 'absolute', right: '6px', bottom: '6px', padding: '2px 6px', borderRadius: '4px',
          background: 'rgba(10,14,23,0.78)', color: COLORS.text, display: 'flex', pointerEvents: 'none' }}>
          <Icon name="play" size={12} />
        </span>
      )}
      {selecting && (
        <span aria-hidden="true" style={{ position: 'absolute', left: '6px', top: '6px', width: '24px', height: '24px', borderRadius: '50%',
          background: selected ? COLORS.accentBright : 'rgba(10,14,23,0.55)', border: selected ? 0 : `2px solid ${COLORS.text}`,
          boxSizing: 'border-box', color: COLORS.bg, display: 'flex', alignItems: 'center', justifyContent: 'center', pointerEvents: 'none' }}>
          {selected && <Icon name="check" size={16} />}
        </span>
      )}
    </div>
  )
}

/* Items, newest first, drawn as days of tiles. */
export function Days({ items, layout, selection, onOpen, onToggle }) {
  const days = groupByDay(items)
  const selecting = selection.size > 0
  return days.map((day) => (
    <section key={day.key} aria-label={day.label}>
      <h3 style={{ margin: 0, padding: '14px 14px 10px', fontSize: '15px', fontWeight: 650, fontFamily: FONT.sans }}>
        {day.label}
        <span style={{ marginLeft: '8px', fontSize: '13px', fontWeight: 400, color: COLORS.textDim }}>
          {day.items.length} {day.items.length === 1 ? 'item' : 'items'}
        </span>
      </h3>
      <div style={{ display: 'grid', gridTemplateColumns: `repeat(${layout.columns}, ${layout.tile}px)`, gap: `${layout.gap}px` }}>
        {day.items.map((item) => (
          <Tile key={item.id} item={item} size={layout.tile} selecting={selecting} selected={selection.has(item.id)}
            onOpen={() => onOpen(items, item.index)} onToggle={onToggle} />
        ))}
      </div>
    </section>
  ))
}
