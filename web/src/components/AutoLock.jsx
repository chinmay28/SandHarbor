import React, { useEffect, useState } from 'react'
import { COLORS, FONT } from '../theme'
import { api } from '../api'
import { Modal, Button } from './ui'
import { Choice } from './CloudHealth'
import {
  autoLockFromInput, autoLockPresets, autoLockProblem, autoLockToInput, formatAutoLock,
} from '../autoLock'

/* How long the vault may sit unused before it locks itself.

   The server is started with one answer (--idle-timeout, half an hour if
   nothing was said) and until now that was the only place to give one: a
   flag, on a command line, on a machine most people set up once. This is the
   same answer on the page. A length chosen here wins over the flag and takes
   effect at once, for the sessions already open as well as the next; "Use the
   server's" takes the choice away again.

   A day is the most that can be chosen here. Longer than that is leaving the
   keys in memory more or less for good, which is a decision about the server
   and stays where the server is started.

   Immich's apps are left out of it. A phone that backs up in the background
   is signed out when its session lapses, so a session opened through
   Immich's API keeps the server's own timeout whatever is chosen here.

   The range arrives with the reading, so the page refuses nothing the server
   would not. */
export default function AutoLock({ zIndex, onClose, onChanged }) {
  const [view, setView] = useState(null)
  const [error, setError] = useState(null)
  const [saving, setSaving] = useState(false)
  const [typed, setTyped] = useState({ value: '', unit: 'minutes' })

  const show = (next) => {
    setView(next)
    setTyped(autoLockToInput(next.idle_timeout_seconds))
  }

  useEffect(() => {
    api.autoLock().then(show).catch((err) => setError(err.message))
  }, [])

  const apply = async (call) => {
    setSaving(true)
    setError(null)
    try {
      const next = await call()
      show(next)
      if (onChanged) onChanged(next)
    } catch (err) {
      setError(err.message)
    } finally {
      setSaving(false)
    }
  }

  const choose = (seconds) => apply(() => api.setAutoLock(seconds))

  const seconds = autoLockFromInput(typed.value, typed.unit)
  const problem = view ? autoLockProblem(seconds, view) : null
  const unchanged = view && seconds === view.idle_timeout_seconds && view.custom

  return (
    <Modal
      title="Auto-lock"
      subtitle="How long the vault stays unlocked with nobody using it"
      onClose={onClose}
      width={520}
      zIndex={zIndex}
    >
      <p style={paragraph}>
        Left alone for this long, the vault locks itself: the keys leave
        memory and every session and stream link stops working until the
        password is typed again. An upload, a download or a film that is still
        going counts as use for as long as it runs; a tab left open does not.
      </p>

      {error && <p style={warning}>{error}</p>}
      {!view && !error && <p style={muted}>Reading the timeout…</p>}

      {view && (
        <>
          <div style={heading}>Lock after</div>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
            {autoLockPresets(view).map((preset) => (
              <Choice
                key={preset}
                label={formatAutoLock(preset)}
                on={view.idle_timeout_seconds === preset}
                disabled={saving}
                onClick={() => choose(preset)}
              />
            ))}
          </div>

          <div style={{ ...heading, marginTop: '18px' }}>Or exactly</div>
          <form
            onSubmit={(e) => { e.preventDefault(); if (!problem) choose(seconds) }}
            style={{ display: 'flex', gap: '8px', alignItems: 'center', flexWrap: 'wrap' }}
          >
            <input
              type="number"
              inputMode="decimal"
              min="0"
              step="any"
              value={typed.value}
              disabled={saving}
              onChange={(e) => setTyped({ ...typed, value: e.target.value })}
              aria-label="Auto-lock timeout"
              style={{ ...field, width: '90px', textAlign: 'right', borderColor: problem ? COLORS.error : COLORS.border }}
            />
            <select
              aria-label="Auto-lock timeout unit"
              value={typed.unit}
              disabled={saving}
              onChange={(e) => setTyped({ ...typed, unit: e.target.value })}
              style={field}
            >
              <option value="minutes">minutes</option>
              <option value="hours">hours</option>
            </select>
            <Button type="submit" variant="primary" disabled={saving || !!problem || unchanged}>Save</Button>
          </form>
          <p style={{ ...muted, margin: '8px 0 0', color: problem ? COLORS.warn : COLORS.textMuted }}>
            {problem || `From ${formatAutoLock(view.min_seconds)} to ${formatAutoLock(view.max_seconds)}.`}
          </p>

          <div style={{ display: 'flex', gap: '10px', alignItems: 'center', marginTop: '18px', flexWrap: 'wrap' }}>
            <p style={{ ...muted, flex: 1, minWidth: '200px' }}>
              {view.custom
                ? <>The server itself was started with {formatAutoLock(view.server_seconds)}; what is chosen here is used instead.</>
                : <>This is the server&apos;s own timeout, set where it is started. Choosing a length above replaces it.</>}
            </p>
            {view.custom && (
              <Button onClick={() => apply(() => api.resetAutoLock())} disabled={saving}>
                Use the server&apos;s
              </Button>
            )}
          </div>

          {/* Only on a server answering Immich's API. Its apps are held to
              the server's own timeout, never this one, and the vault stays
              open while one is signed in — worth saying, since otherwise a
              short timeout here would seem not to work. */}
          {view.immich_seconds > 0 && (
            <p style={{ ...muted, marginTop: '12px' }}>
              Immich&apos;s apps are not affected: they stay signed in for
              the server&apos;s own {formatAutoLock(view.immich_seconds)}, and
              the vault stays unlocked while one of them is.
            </p>
          )}
        </>
      )}
    </Modal>
  )
}

const paragraph = {
  margin: '0 0 14px',
  fontFamily: FONT.sans,
  fontSize: '12px',
  lineHeight: 1.6,
  color: COLORS.textDim,
}

const muted = {
  margin: 0,
  fontFamily: FONT.sans,
  fontSize: '11px',
  lineHeight: 1.6,
  color: COLORS.textMuted,
}

const warning = {
  margin: '0 0 14px',
  padding: '10px 12px',
  fontFamily: FONT.sans,
  fontSize: '11.5px',
  lineHeight: 1.6,
  color: COLORS.warn,
  background: COLORS.surfaceRaised,
  border: `1px solid ${COLORS.border}`,
  borderRadius: '6px',
}

const heading = {
  fontFamily: FONT.mono,
  fontSize: '10px',
  fontWeight: 700,
  letterSpacing: '1.2px',
  textTransform: 'uppercase',
  color: COLORS.textMuted,
  marginBottom: '10px',
}

const field = {
  padding: '8px 10px',
  background: COLORS.bg,
  border: `1px solid ${COLORS.border}`,
  borderRadius: '6px',
  color: COLORS.text,
  fontFamily: FONT.mono,
  fontSize: '12px',
}
