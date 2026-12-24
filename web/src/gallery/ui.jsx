import React, { useEffect, useState } from 'react'
import { APP_VERSION } from '../version'
import { COLORS, FONT } from '../theme'
import { Icon } from './icons'

export { COLORS, FONT }

/* The two-hand wordmark: SAND set, Gallery written. */
/* The name, with the version beneath it as SAND Vault's header has it: the
   same number, from the same build, so the two apps and the server agree. */
export function Wordmark({ size = 17, version = true }) {
  const name = (
    <span style={{ display: 'inline-flex', alignItems: 'baseline', gap: '6px', whiteSpace: 'nowrap' }}>
      <span style={{ fontFamily: FONT.mono, fontSize: `${size}px`, fontWeight: 700, letterSpacing: '0.2em' }}>SAND</span>
      <span style={{ fontFamily: "'Sand Gallery Script', 'Snell Roundhand', 'Apple Chancery', cursive", fontSize: `${Math.round(size * 1.45)}px`, color: COLORS.accentBright, lineHeight: 1 }}>Gallery</span>
    </span>
  )
  if (!version) return name
  return (
    <span style={{ display: 'inline-flex', flexDirection: 'column', alignItems: size > 20 ? 'center' : 'flex-start', lineHeight: 1.1 }}>
      {name}
      <span style={{ fontFamily: FONT.mono, fontVariantNumeric: 'tabular-nums', fontSize: size > 20 ? '11px' : '10px', fontWeight: 500,
        letterSpacing: '0.05em', color: COLORS.textMuted, marginTop: '2px' }}>{APP_VERSION}</span>
    </span>
  )
}

export function Mark({ size = 34 }) {
  return <img src="/gallery/icon-192.png" alt="" width={size} height={size}
    style={{ borderRadius: `${Math.round(size * 0.22)}px`, display: 'block', flexShrink: 0 }} />
}

/* A square button that is only an icon; the label is for whoever cannot see it. */
export function IconButton({ icon, label, onClick, color = COLORS.text, size = 22, disabled }) {
  return (
    <button type="button" aria-label={label} title={label} onClick={onClick} disabled={disabled} style={{
      width: '44px', height: '44px', display: 'flex', alignItems: 'center', justifyContent: 'center',
      background: 'none', border: 0, padding: 0, color, opacity: disabled ? 0.4 : 1, borderRadius: '10px', flexShrink: 0,
    }}>
      <Icon name={icon} size={size} />
    </button>
  )
}

export function Button({ children, onClick, primary, danger, disabled, type = 'button', wide }) {
  const bg = primary ? COLORS.accentBright : 'transparent'
  const fg = primary ? COLORS.bg : danger ? '#fca5a5' : COLORS.text
  return (
    <button type={type} onClick={onClick} disabled={disabled} style={{
      minHeight: '44px', padding: '0 18px', borderRadius: '10px', fontSize: '15px', fontWeight: 650,
      background: bg, color: fg, border: primary ? 0 : `1px solid ${danger ? '#7f1d1d' : COLORS.borderBright}`,
      opacity: disabled ? 0.5 : 1, width: wide ? '100%' : undefined,
      display: 'inline-flex', alignItems: 'center', justifyContent: 'center', gap: '8px',
    }}>{children}</button>
  )
}

export const inputStyle = {
  height: '48px', boxSizing: 'border-box', padding: '0 14px', borderRadius: '10px', width: '100%',
  border: `1px solid ${COLORS.borderBright}`, background: COLORS.surface, color: COLORS.text,
  fontSize: '16px', fontFamily: 'inherit',
}

export function Field({ label, hint, children }) {
  return (
    <label style={{ display: 'flex', flexDirection: 'column', gap: '6px', fontSize: '13px', color: COLORS.textDim }}>
      {label}
      {children}
      {hint && <span style={{ fontSize: '12px', lineHeight: 1.45 }}>{hint}</span>}
    </label>
  )
}

export function ErrorNote({ children }) {
  if (!children) return null
  return <p role="alert" style={{ margin: 0, padding: '10px 12px', borderRadius: '10px', background: '#2a1215',
    border: '1px solid #7f1d1d', color: '#fecaca', fontSize: '14px', lineHeight: 1.45 }}>{children}</p>
}

/* A sheet from the bottom on a phone, a dialog in the middle on a desk. */
export function Sheet({ title, onClose, children, wide }) {
  useEffect(() => {
    const onKey = (e) => { if (e.key === 'Escape') onClose() }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])
  return (
    <div style={{ position: 'fixed', inset: 0, zIndex: 40, display: 'flex', flexDirection: 'column',
      justifyContent: wide ? 'center' : 'flex-end', alignItems: 'center' }}>
      <div onClick={onClose} aria-hidden="true" style={{ position: 'absolute', inset: 0, background: 'rgba(4,7,13,0.6)' }} />
      <div role="dialog" aria-modal="true" aria-label={title} style={{
        position: 'relative', width: '100%', maxWidth: '480px', maxHeight: '86%', overflowY: 'auto', boxSizing: 'border-box',
        background: COLORS.surface, border: `1px solid ${COLORS.borderBright}`,
        borderRadius: wide ? '18px' : '22px 22px 0 0', padding: '18px 18px calc(18px + env(safe-area-inset-bottom))',
        display: 'flex', flexDirection: 'column', gap: '12px',
      }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
          <h2 style={{ margin: 0, fontSize: '19px', fontWeight: 650, flex: 1 }}>{title}</h2>
          <IconButton icon="close" label="Close" onClick={onClose} />
        </div>
        {children}
      </div>
    </div>
  )
}

/* Whether the window is wide enough for a sidebar. */
export function useWide(min = 900) {
  const query = `(min-width: ${min}px)`
  const [wide, setWide] = useState(() => window.matchMedia(query).matches)
  useEffect(() => {
    const mq = window.matchMedia(query)
    const on = () => setWide(mq.matches)
    mq.addEventListener('change', on)
    return () => mq.removeEventListener('change', on)
  }, [query])
  return wide
}

export const page = { fontFamily: FONT.sans, color: COLORS.text, background: COLORS.bg }
