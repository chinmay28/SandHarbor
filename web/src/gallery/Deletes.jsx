import React from 'react'
import { COLORS, Button, IconButton, Sheet } from './ui'
import { Icon } from './icons'
import { fraction, progressText } from './deletes'

/* How far a delete is, as a bar. */
function Bar({ run, height = 6, width = '100%' }) {
  const percent = Math.round(fraction(run) * 100)
  return (
    <span role="progressbar" aria-label="Deleted so far" aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent}
      style={{ display: 'block', width, height: `${height}px`, borderRadius: `${height / 2}px`, background: COLORS.border, overflow: 'hidden', flexShrink: 0 }}>
      <span style={{ display: 'block', height: '100%', width: `${percent}%`, background: COLORS.accentBright, transition: 'width 200ms linear' }} />
    </span>
  )
}

/* A delete under way, in front: how far it is, and the two things that can be
   done about it. Closing the sheet is sending it to the background. */
export function DeleteSheet({ entry, wide, onBackground, onStop }) {
  // Asked for and not yet answered: there is no run to cancel or tuck away
  // until the vault names it, a moment from now.
  const starting = !!entry.run?.starting
  return (
    <Sheet title="Deleting from the vault" onClose={starting ? () => {} : onBackground} wide={wide}>
      <p role="status" style={{ margin: 0, fontSize: '15px' }}>{progressText(entry.run, entry.stopping)}</p>
      <Bar run={entry.run} />
      <p style={{ margin: 0, fontSize: '13px', lineHeight: 1.5, color: COLORS.textDim }}>
        The vault does this on its own: it carries on in the background, and with this page closed. Cancelling keeps
        whatever has not been erased yet.</p>
      <div style={{ display: 'flex', gap: '10px', flexWrap: 'wrap' }}>
        <Button primary disabled={starting} onClick={onBackground}>Run in background</Button>
        <Button danger disabled={starting || entry.stopping} onClick={onStop}>{entry.stopping ? 'Stopping…' : 'Cancel'}</Button>
      </div>
    </Sheet>
  )
}

/* A delete under way, out of the way: one line above the pictures. */
export function DeleteStrip({ entry, onShow, onStop }) {
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: '10px', margin: '0 12px 6px', padding: '0 4px 0 12px', minHeight: '44px',
      borderRadius: '10px', background: COLORS.surface, border: `1px solid ${COLORS.border}`, fontSize: '13px', flexShrink: 0 }}>
      <span style={{ color: '#fca5a5', display: 'flex' }}><Icon name="trash" size={20} /></span>
      <button type="button" onClick={onShow} disabled={!!entry.run?.starting} aria-label="Show this delete" style={{ flex: 1, minWidth: 0, minHeight: '44px', display: 'flex', alignItems: 'center',
        gap: '10px', background: 'none', border: 0, padding: 0, color: COLORS.text, fontSize: '13px', textAlign: 'left' }}>
        <span role="status" style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
          {progressText(entry.run, entry.stopping)}</span>
        <Bar run={entry.run} height={4} width="72px" />
      </button>
      <IconButton icon="close" label="Cancel this delete" onClick={onStop} disabled={entry.stopping || !!entry.run?.starting} />
    </div>
  )
}
