import React, { useCallback, useEffect, useState } from 'react'
import { COLORS, FONT } from '../theme'
import {
  ACTIVITY_PAGE, accountLine, activityCount, activityTitle, activityTone, pageCount, pageOf, slowestAccount,
  tookText, whenText,
} from '../activityLog'

/* The activity log, drawn: what the vault did, newest first, a page at a
   time, each entry opening to say how long every account took to answer.

   It is given the two calls it makes — `load(offset, limit)` and `clear()` —
   rather than an api module, and draws itself from the theme alone, because
   two pages show it and each has its own of everything else: Vault settings
   (ActivityLog, below) and SAND Gallery's settings. */

const plain = {
  minHeight: '44px', padding: '0 14px', borderRadius: '8px', background: 'none',
  border: `1px solid ${COLORS.border}`, color: COLORS.text, fontFamily: FONT.sans, fontSize: '13px', cursor: 'pointer',
}

function Entry({ entry }) {
  const [open, setOpen] = useState(false)
  const tone = COLORS[activityTone(entry)]
  const slow = slowestAccount(entry)
  const accounts = entry.accounts || []
  const notes = entry.notes || []
  const more = accounts.length > 0 || notes.length > 0 || entry.error || entry.notes_left_out > 0

  return (
    <li style={{ listStyle: 'none', borderBottom: `1px solid ${COLORS.border}` }}>
      <button type="button" onClick={() => more && setOpen(!open)} aria-expanded={more ? open : undefined}
        style={{ display: 'flex', alignItems: 'flex-start', gap: '10px', width: '100%', minHeight: '52px', padding: '10px 2px',
          background: 'none', border: 0, color: COLORS.text, textAlign: 'left', fontFamily: FONT.sans, cursor: more ? 'pointer' : 'default' }}>
        <span aria-hidden="true" style={{ width: '8px', height: '8px', marginTop: '6px', borderRadius: '50%', background: tone, flexShrink: 0 }} />
        <span style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', gap: '3px' }}>
          <span style={{ fontSize: '14px', lineHeight: 1.35, wordBreak: 'break-word' }}>{activityTitle(entry)}</span>
          <span style={{ fontSize: '12px', lineHeight: 1.45, color: COLORS.textDim }}>
            {whenText(entry.started_at)} · {activityCount(entry)}
            {slow && <> · slowest account <span style={{ color: COLORS.text }}>{slow.name}</span></>}
          </span>
        </span>
        <span style={{ flexShrink: 0, fontFamily: FONT.mono, fontSize: '12px', color: COLORS.text, whiteSpace: 'nowrap', marginTop: '2px' }}>
          {tookText(entry.took_ms)}{more && <span aria-hidden="true" style={{ color: COLORS.textMuted }}> {open ? '▾' : '▸'}</span>}
        </span>
      </button>

      {open && (
        <div style={{ padding: '0 2px 12px 20px', display: 'flex', flexDirection: 'column', gap: '8px', fontSize: '12px', lineHeight: 1.5 }}>
          {entry.error && <p style={{ margin: 0, color: COLORS.error, wordBreak: 'break-word' }}>{entry.error}</p>}
          {accounts.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
              <span style={{ color: COLORS.textMuted }}>How long each account took to answer</span>
              {accounts.map((a) => (
                <span key={a.name} style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
                  <span style={{ color: COLORS.text, minWidth: '96px' }}>{a.name}</span>
                  <span style={{ color: a.failed ? COLORS.warn : COLORS.textDim, fontFamily: FONT.mono }}>{accountLine(a)}</span>
                </span>
              ))}
            </div>
          )}
          {notes.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '2px' }}>
              <span style={{ color: COLORS.textMuted }}>Left behind</span>
              {notes.map((note, i) => <span key={i} style={{ color: COLORS.warn, wordBreak: 'break-word' }}>{note}</span>)}
            </div>
          )}
          {entry.notes_left_out > 0 && (
            <span style={{ color: COLORS.textMuted }}>
              {notes.length > 0 ? `and ${entry.notes_left_out.toLocaleString()} more` : `${entry.notes_left_out.toLocaleString()} parts left behind`}
            </span>
          )}
        </div>
      )}
    </li>
  )
}

export default function ActivityList({ load, clear }) {
  const [page, setPage] = useState(null)
  const [offset, setOffset] = useState(0)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const fetchPage = useCallback(async (at) => {
    setBusy(true); setError('')
    try {
      const next = await load(at, ACTIVITY_PAGE)
      // A page past the end — the log was cleared or aged out from under it —
      // is answered with the last one there is.
      if (next.total > 0 && next.entries.length === 0 && at > 0) {
        const last = (pageCount(next.total) - 1) * ACTIVITY_PAGE
        setOffset(last)
        setPage(await load(last, ACTIVITY_PAGE))
      } else {
        setOffset(at)
        setPage(next)
      }
    } catch (err) { setError(err.message || 'The log could not be read') }
    setBusy(false)
  }, [load])

  useEffect(() => { fetchPage(0) }, [fetchPage])

  const forget = async () => {
    setBusy(true); setError('')
    try { setPage(await clear()); setOffset(0) } catch (err) { setError(err.message || 'The log could not be cleared') }
    setBusy(false)
  }

  if (!page) {
    return <p role="status" style={{ margin: 0, fontSize: '13px', color: error ? COLORS.error : COLORS.textDim }}>{error || 'Reading the log…'}</p>
  }

  const pages = pageCount(page.total)
  const at = pageOf(offset)
  const keep = page.keep_days || 30

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '10px', fontFamily: FONT.sans }}>
      {error && <p role="alert" style={{ margin: 0, fontSize: '13px', color: COLORS.error }}>{error}</p>}

      {page.total === 0 ? (
        <p style={{ margin: 0, fontSize: '13px', lineHeight: 1.5, color: COLORS.textDim }}>
          Nothing yet. Deletes are written here when they end, with how long they took.</p>
      ) : (
        <ul style={{ margin: 0, padding: 0, borderTop: `1px solid ${COLORS.border}`, opacity: busy ? 0.6 : 1 }}>
          {page.entries.map((entry) => <Entry key={entry.id} entry={entry} />)}
        </ul>
      )}

      <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
        {pages > 1 && (
          <nav aria-label="Pages of the log" style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <button type="button" style={{ ...plain, opacity: at <= 1 ? 0.4 : 1 }} disabled={busy || at <= 1}
              onClick={() => fetchPage(offset - ACTIVITY_PAGE)}>Newer</button>
            <span role="status" style={{ fontSize: '12px', color: COLORS.textDim, whiteSpace: 'nowrap' }}>Page {at} of {pages}</span>
            <button type="button" style={{ ...plain, opacity: at >= pages ? 0.4 : 1 }} disabled={busy || at >= pages}
              onClick={() => fetchPage(offset + ACTIVITY_PAGE)}>Older</button>
          </nav>
        )}
        <span style={{ flex: 1 }} />
        {page.total > 0 && (
          <button type="button" style={{ ...plain, color: COLORS.textDim }} disabled={busy} onClick={forget}>Clear the log</button>
        )}
      </div>

      <p style={{ margin: 0, fontSize: '11px', lineHeight: 1.5, color: COLORS.textMuted }}>
        Entries are kept for {keep} days and then dropped. The log is stored beside the vault, encrypted, and can be
        read only while the vault is unlocked.</p>
    </div>
  )
}
