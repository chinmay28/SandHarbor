import React, { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { COLORS, FONT } from '../theme'
import { api } from '../api'
import { Banner, Button, Modal, PasswordInput, Spinner } from './ui'
import { DEFAULT_IDLE, IDLE_CHOICES, formatLeft, secondsLeft } from '../restricted'

/* Restricted files in the browser.

   A restricted file is listed like any other and its contents are not served —
   no preview, download, stream or thumbnail — until restricted files are
   opened with a password of their own. The server enforces it; this is the
   asking. Anything about to read a file calls ensureOpen() first, which says
   yes at once while they are open and otherwise asks for the password, so a
   click on a restricted file is a password prompt and then the file, rather
   than a refusal.

   The state lives here, in a context, because every row needs to ask and the
   header needs to show it; App renders the provider around the browser. */

const POLL_MS = 30_000

const RestrictedContext = createContext(null)

/* What a component outside a provider gets: nothing restricted, nothing to
   ask. Lets a row be drawn on its own, in a test or a dialog. */
const NONE = {
  status: null,
  left: 0,
  ensureOpen: async () => true,
  ensureConfigured: async () => true,
  close: async () => {},
  refresh: async () => {},
  setUp: () => {},
}

export function useRestricted() {
  return useContext(RestrictedContext) ?? NONE
}

/* onChange hears that restricted files opened or closed — the listing then
   has thumbnails to draw, or not. */
export function RestrictedProvider({ enabled = true, onChange, children }) {
  const [status, setStatus] = useState(null)
  const [fetchedAt, setFetchedAt] = useState(0)
  const [now, setNow] = useState(() => Date.now())
  /* The dialog up, if any, and the promise waiting on it: 'open' to open
     them, 'setup' to set the password first. */
  const [prompt, setPrompt] = useState(null)
  const changed = useRef(onChange)
  changed.current = onChange

  const take = useCallback((next) => {
    setStatus((before) => {
      if (before && before.open !== next.open) changed.current?.()
      return next
    })
    setFetchedAt(Date.now())
  }, [])

  const refresh = useCallback(async () => {
    try {
      take(await api.restrictedStatus())
    } catch {
      // A vault that locked under us is the lock screen's news to break.
    }
  }, [take])

  useEffect(() => {
    if (!enabled) return undefined
    refresh()
    const poll = setInterval(refresh, POLL_MS)
    const onFocus = () => refresh()
    window.addEventListener('focus', onFocus)
    return () => { clearInterval(poll); window.removeEventListener('focus', onFocus) }
  }, [enabled, refresh])

  /* A second hand for the countdown while they are open, and a fresh status
     the moment it runs out — reads elsewhere may have moved it on. */
  const left = secondsLeft(status, fetchedAt, now)
  useEffect(() => {
    if (!status?.open) return undefined
    const tick = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(tick)
  }, [status?.open])
  useEffect(() => {
    if (status?.open && left === 0) refresh()
  }, [status?.open, left, refresh])

  const ask = useCallback((kind) => new Promise((resolve) => setPrompt({ kind, resolve })), [])
  const settle = (value) => {
    prompt?.resolve(value)
    setPrompt(null)
  }

  const ensureConfigured = useCallback(async () => {
    if (status?.configured) return true
    return ask('setup')
  }, [status, ask])

  const ensureOpen = useCallback(async () => {
    if (status?.open && secondsLeft(status, fetchedAt, Date.now()) > 0) return true
    if (!status?.configured) {
      // Nothing is restricted without a password, so a refusal here is one
      // from a moment ago; ask for the status rather than a password.
      await refresh()
      return false
    }
    return ask('open')
  }, [status, fetchedAt, refresh, ask])

  const close = useCallback(async () => {
    try {
      take(await api.closeRestricted())
    } catch {
      refresh()
    }
  }, [take, refresh])

  const value = useMemo(() => ({
    status, left, ensureOpen, ensureConfigured, close, refresh,
    setUp: () => ask('setup'),
  }), [status, left, ensureOpen, ensureConfigured, close, refresh, ask])

  return (
    <RestrictedContext.Provider value={value}>
      {children}
      {prompt?.kind === 'open' && (
        <OpenRestricted
          onClose={() => settle(false)}
          onOpened={(next) => { take(next); settle(true) }}
        />
      )}
      {prompt?.kind === 'setup' && (
        <RestrictedPassword
          status={status}
          onClose={() => settle(false)}
          onDone={(next) => { take(next); settle(!!next?.configured) }}
        />
      )}
    </RestrictedContext.Provider>
  )
}

/* The header's switch: shown once a password is set. Closed, it opens them;
   open, it says for how long unused and closes them. */
export function RestrictedButton({ mobile }) {
  const { status, left, ensureOpen, close } = useRestricted()
  if (!status?.configured) return null

  const open = status.open && left > 0
  const label = open ? `Restricted files are open — they close after ${formatLeft(left)} unused. Close them now`
    : 'Restricted files are closed. Open them'
  return (
    <Button
      size="sm"
      variant="ghost"
      onClick={() => (open ? close() : ensureOpen())}
      data-icon-button={mobile || undefined}
      title={label}
      aria-label={label}
      aria-pressed={open}
      style={{
        ...(mobile ? { fontSize: '15px', padding: '4px 8px', minWidth: '44px', justifyContent: 'center' } : null),
        ...(open ? { color: COLORS.warn } : null),
      }}
    >
      {open ? '🔓' : '🔏'}
      {!mobile && (open ? ` Restricted · ${formatLeft(left)}` : ' Restricted')}
    </Button>
  )
}

/* A small mark for a restricted row, beside its name. */
export function RestrictedMark({ size = 11, title = 'Restricted: listed, not opened without the restricted-files password' }) {
  return (
    <span
      title={title}
      aria-label="Restricted"
      role="img"
      style={{ fontSize: `${size}px`, lineHeight: 1, flexShrink: 0, opacity: 0.85 }}
    >🔏</span>
  )
}

/* Asks for the password, and how long they should stay open unused. */
function OpenRestricted({ onClose, onOpened }) {
  const [password, setPassword] = useState('')
  const [minutes, setMinutes] = useState(DEFAULT_IDLE)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(null)

  const submit = async (e) => {
    e.preventDefault()
    setError(null)
    setBusy(true)
    try {
      const next = await api.openRestricted(password, minutes)
      setPassword('')
      onOpened(next)
    } catch (err) {
      setError(err.code === 'WRONG_PASSWORD'
        ? 'That is not the password for restricted files.'
        : err.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal title="Open restricted files" onClose={onClose} zIndex={130} width={420}>
      <form onSubmit={submit}>
        {error && <Banner tone="error">{error}</Banner>}
        <PasswordInput
          label="Password for restricted files"
          value={password}
          autoFocus
          onChange={(e) => setPassword(e.target.value)}
          help="Not your vault password — restricted files have their own."
        />
        <label style={{
          display: 'flex', alignItems: 'center', gap: '10px', marginTop: '14px',
          fontFamily: FONT.sans, fontSize: '12.5px', color: COLORS.textDim,
        }}>
          Close them after
          <select
            value={minutes}
            onChange={(e) => setMinutes(Number(e.target.value))}
            style={{
              minHeight: '38px', padding: '0 10px', borderRadius: '6px',
              background: COLORS.bg, color: COLORS.text, border: `1px solid ${COLORS.border}`,
              fontFamily: FONT.mono, fontSize: '12.5px',
            }}
          >
            {IDLE_CHOICES.map((c) => <option key={c.minutes} value={c.minutes}>{c.label}</option>)}
          </select>
          unused
        </label>
        <p style={{ fontFamily: FONT.sans, fontSize: '11.5px', color: COLORS.textMuted, lineHeight: 1.5, margin: '10px 0 0' }}>
          Open for everything connected to this vault — this browser, a mounted drive, a TV — until
          none has been read for that long, or until you close them or the vault locks.
        </p>
        <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end', marginTop: '16px' }}>
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" disabled={busy || !password}>{busy ? <Spinner /> : 'Open'}</Button>
        </div>
      </form>
    </Modal>
  )
}

/* Setting the password, changing it, or taking it away. */
export function RestrictedPassword({ status, zIndex = 130, onClose, onDone }) {
  const configured = !!status?.configured
  const [mode, setMode] = useState(configured ? 'change' : 'set')
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [confirm, setConfirm] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(null)

  const submit = async (e) => {
    e.preventDefault()
    setError(null)
    if (mode !== 'remove' && next !== confirm) {
      setError('The two passwords do not match.')
      return
    }
    setBusy(true)
    try {
      const result = mode === 'remove'
        ? await api.removeRestrictedPassword(current)
        : await api.setRestrictedPassword(next, configured ? current : '')
      onDone(result)
    } catch (err) {
      setError(err.code === 'WRONG_PASSWORD'
        ? 'That is not the current password for restricted files.'
        : err.message)
    } finally {
      setBusy(false)
    }
  }

  const title = { set: 'Set a password for restricted files', change: 'Change the restricted-files password', remove: 'Remove the restricted-files password' }[mode]

  return (
    <Modal title={title} onClose={onClose} zIndex={zIndex} width={440}>
      <form onSubmit={submit}>
        <p style={{ fontFamily: FONT.sans, fontSize: '12.5px', color: COLORS.textDim, lineHeight: 1.55, marginTop: 0 }}>
          {mode === 'remove'
            ? 'Only once nothing is restricted: unrestrict every file and folder first.'
            : 'A restricted file or folder is still listed — name, size, dates — but nothing in it opens, downloads, streams or shows a picture without this password. It is a lock on what SAND serves, not a second encryption: for what must stay unreadable to whoever has the vault password, use a sub vault.'}
        </p>
        {error && <Banner tone="error">{error}</Banner>}
        {configured && (
          <PasswordInput
            label="Current password for restricted files"
            value={current}
            autoFocus
            onChange={(e) => setCurrent(e.target.value)}
          />
        )}
        {mode !== 'remove' && (
          <>
            <PasswordInput
              label={configured ? 'New password' : 'Password for restricted files'}
              value={next}
              autoFocus={!configured}
              onChange={(e) => setNext(e.target.value)}
              help="Not your vault password. There is no way to recover it: restricted files stay restricted without it."
            />
            <PasswordInput label="Again" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
          </>
        )}
        <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end', alignItems: 'center', marginTop: '16px', flexWrap: 'wrap' }}>
          {configured && (
            <Button type="button" variant="ghost" size="sm"
              onClick={() => { setError(null); setMode(mode === 'remove' ? 'change' : 'remove') }}
              style={{ marginRight: 'auto' }}>
              {mode === 'remove' ? 'Change it instead' : 'Remove it'}
            </Button>
          )}
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button
            type="submit"
            variant={mode === 'remove' ? 'danger' : undefined}
            disabled={busy || (configured && !current) || (mode !== 'remove' && !next)}
          >
            {busy ? <Spinner /> : { set: 'Set password', change: 'Change password', remove: 'Remove password' }[mode]}
          </Button>
        </div>
      </form>
    </Modal>
  )
}

/* Marking or unmarking a file or folder from its menu: asks for whatever it
   needs first — a password set, to restrict; restricted files open, to
   unrestrict — and refreshes the listing after. */
export function useRestrictToggle({ path, vault = '', onRefresh, onError }) {
  const { ensureOpen, ensureConfigured } = useRestricted()
  return useCallback(async (on) => {
    const ready = on ? await ensureConfigured() : await ensureOpen()
    if (!ready) return
    try {
      await api.setRestricted(path, on, vault)
      onRefresh?.()
    } catch (err) {
      onError?.(err.message)
    }
  }, [path, vault, ensureOpen, ensureConfigured, onRefresh, onError])
}

/* Runs a content action — open, download, stream — on a restricted file only
   once restricted files are open, asking for the password if they are not. */
export function useRestrictedGuard(restricted) {
  const { ensureOpen } = useRestricted()
  return useCallback((action) => async (...args) => {
    if (restricted && !(await ensureOpen())) return
    return action(...args)
  }, [restricted, ensureOpen])
}
