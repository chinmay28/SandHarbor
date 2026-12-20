import { useEffect, useRef, useState } from 'react'
import { api } from '../api'
import { useMkvConvert } from '../hooks'
import { describeMkv, mkvNameFor, mkvOutcomeText, mkvQueuePlace, mkvRecentLine, mkvWaitingText } from '../mkv'
import { claimRun } from '../runClaims'
import { COLORS, FONT, formatBytes, isDiscImage } from '../theme'
import { Banner, Button, LoadProgress, Modal, Spinner } from './ui'

/* Converting a film to an MKV.

   Two kinds of file get this dialog, and the server does the same work for
   both: every track copied into an MKV, none re-encoded.

   A Blu-ray disc image keeps its film in a container a TV's player reads
   fewer kinds of sound and subtitle out of than out of an MKV. The MKV is
   written beside the image, which stays.

   A transport stream — a ".ts", which is what a film saved from an HLS
   playlist is — is a whole film in a container made for broadcasting: it
   does not say how long it runs, has no index to seek by, and no browser
   plays it. The MKV takes its place, once the server has checked it against
   the stream.

   It is a long job and a large file, so nothing starts until it has been
   said what will happen and agreed to. After that the work is the server's:
   this dialog can be closed and opened again, and finds the run where it is.
   One runs at a time; a file asked for while another is going waits its
   turn. */
export default function ConvertMkv({ file, zIndex, onClose, onDone }) {
  const { status, start: begin, refresh, error: startError } = useMkvConvert()
  const [error, setError] = useState(null)
  const [busy, setBusy] = useState(false)
  /* Whether the run this dialog is showing finish has already been reported
     to the page behind, which redraws the folder to show the new file. */
  const reported = useRef(null)

  const stream = !isDiscImage(file.name)
  const mine = !!status && status.scope === file.id
  const running = !!status && status.running
  const place = mkvQueuePlace(status, file.id)
  const result = mine && !running ? status.result : null
  const failed = mine && !running ? status.error : ''

  /* While this dialog is open it is the one drawing the run, so the strip
     over the file list leaves it alone; closing the dialog hands it over. */
  const runID = status?.id
  useEffect(() => claimRun('mkv', mine ? runID : undefined), [mine, runID])

  useEffect(() => {
    if (result && reported.current !== status.id) {
      reported.current = status.id
      onDone?.(result)
    }
  }, [result, status, onDone])

  const act = async (work) => {
    setBusy(true)
    setError(null)
    try {
      await work()
    } catch (err) {
      setError(err.message)
    } finally {
      setBusy(false)
    }
  }
  const start = () => act(() => begin(file.id))
  const stop = () => act(async () => { await api.mkvStop(); await refresh() })
  const setAuto = (on) => act(async () => { await api.mkvAuto(on); await refresh() })

  const name = mkvNameFor(file.name)
  const text = { fontFamily: FONT.sans, fontSize: '13px', lineHeight: 1.6, color: COLORS.text }
  const dim = { ...text, color: COLORS.textDim }
  const buttons = { display: 'flex', gap: '8px', justifyContent: 'flex-end', flexWrap: 'wrap', marginTop: '18px' }
  const waiting = mkvWaitingText(status)
  const other = status?.progress?.file?.split('/').pop()

  /* Converting on arrival: the one setting this has, offered where the thing
     it automates is explained. */
  const auto = status && status.available && (
    <label style={{ ...dim, display: 'flex', gap: '8px', alignItems: 'flex-start', marginTop: '14px', cursor: 'pointer' }}>
      <input
        type="checkbox"
        checked={!!status.auto}
        disabled={busy}
        onChange={(e) => setAuto(e.target.checked)}
        style={{ marginTop: '3px' }}
      />
      <span>
        Do this for every transport stream that arrives over the WebDAV
        share, as it arrives. Nothing already stored is touched.
      </span>
    </label>
  )

  /* What became of the last few, which is the only place the ones the
     server started itself are reported once their line over the file list
     has been dismissed. */
  const recent = (status?.recent || []).slice(0, 5)
  const lately = recent.length > 0 && (
    <div style={{ marginTop: '16px', borderTop: `1px solid ${COLORS.border}`, paddingTop: '10px' }}>
      <div style={{ ...dim, fontSize: '11px', textTransform: 'uppercase', letterSpacing: '0.04em', marginBottom: '4px' }}>
        Lately
      </div>
      {recent.map((o) => {
        const line = mkvRecentLine(o)
        const color = { error: COLORS.error, warn: COLORS.warn }[line.tone] || COLORS.textDim
        return (
          <div key={`${o.file}-${o.at}`} style={{ ...dim, fontSize: '12px', color, overflowWrap: 'anywhere' }}>
            {line.text}
          </div>
        )
      })}
    </div>
  )

  let body
  if (!status) {
    body = <div style={{ padding: '32px', textAlign: 'center' }}><Spinner size={20} /></div>
  } else if (!status.available) {
    body = (
      <>
        <Banner tone="warn">{status.reason}</Banner>
        <p style={text}>
          Install it on that machine and try again: on Debian, Ubuntu or a
          Raspberry Pi, <code>sudo apt install ffmpeg</code>, or run the SAND
          installer again, which now installs it.
        </p>
        <div style={buttons}><Button variant="primary" onClick={onClose}>Close</Button></div>
      </>
    )
  } else if (running && mine) {
    const at = describeMkv(status.progress, '')
    body = (
      <>
        <div style={{ display: 'flex', justifyContent: 'center', padding: '18px 0 10px' }}>
          <LoadProgress width={380} label={at.label} fraction={at.fraction} detail={at.detail || null} />
        </div>
        <p style={{ ...dim, textAlign: 'center' }}>
          The server is doing this. You can close this and carry on: a bar
          over the file list follows it, and the {stream ? 'MKV takes the stream’s place' : 'new file appears in the folder'} when
          it is done.{waiting ? ` ${waiting}.` : ''}
        </p>
        <div style={buttons}>
          <Button
            variant="danger"
            disabled={busy}
            onClick={stop}
            title={waiting ? 'Stop this one, and drop the ones waiting behind it' : 'Stop converting'}
          >{waiting ? 'Stop all' : 'Stop'}</Button>
          <Button variant="primary" onClick={onClose}>Close</Button>
        </div>
      </>
    )
  } else if (place > 0) {
    body = (
      <>
        <Banner tone="info">
          Waiting its turn{place > 1 ? `, ${place - 1} ahead of it` : ''}
          {other ? <>: <code>{other}</code> is being converted now</> : null}. One
          runs at a time.
        </Banner>
        <p style={dim}>
          The server will get to it on its own. You can close this and
          carry on.
        </p>
        <div style={buttons}>
          <Button
            variant="danger"
            disabled={busy}
            onClick={stop}
            title="Stop the one running, and drop the ones waiting behind it"
          >Stop all</Button>
          <Button variant="primary" onClick={onClose}>Close</Button>
        </div>
      </>
    )
  } else if (result) {
    const tracks = [
      `${result.video} video`,
      `${result.audio} audio`,
      `${result.subtitles} subtitle`,
    ].join(', ')
    body = (
      <>
        <Banner tone={result.stream && !result.replaced ? 'warn' : 'success'}>
          {result.replaced
            ? <><code>{result.name}</code> has taken this stream’s place in the folder</>
            : <><code>{result.name}</code> is in the folder beside {result.stream ? 'the stream' : 'the image'}</>}
          : {formatBytes(result.size)}, with {tracks} tracks.
          {result.kept ? ` ${result.kept}` : ''}
        </Banner>
        {(result.rewritten || []).length > 0 && (
          <p style={text}>
            Stored another way rather than copied, with the same
            samples: {result.rewritten.join('; ')}.
          </p>
        )}
        {(result.dropped || []).length > 0 && (
          <Banner tone="warn">
            Left out: {result.dropped.join('; ')}.
          </Banner>
        )}
        {(result.warnings || []).map((w) => <Banner key={w} tone="warn">{w}</Banner>)}
        {!result.stream && (
          <p style={dim}>
            The disc image is untouched. Play the new file to check it before
            you remove the image.
          </p>
        )}
        {result.replaced && (
          <p style={dim}>
            Before the stream was removed, the MKV was checked against it:
            the same tracks, and the same running time.
          </p>
        )}
        <div style={buttons}><Button variant="primary" onClick={onClose}>Done</Button></div>
      </>
    )
  } else {
    body = (
      <>
        {failed && <Banner tone="error">{mkvOutcomeText({ error: failed })}</Banner>}
        {stream ? (
          <>
            <p style={text}>
              This rewrites the film as <code>{name}</code>, which then takes
              this file’s place. The picture, every soundtrack and every
              subtitle track are copied as they are: nothing is re-encoded.
              An MKV says how long it runs and seeks by an index, so it plays
              and previews like any other film.
            </p>
            <ul style={{ ...text, paddingLeft: '20px', margin: '10px 0' }}>
              <li>Before the stream is removed, the MKV is checked against it: the same tracks, and the same running time. If it is not the same film, nothing changes.</li>
              <li>While it works, the server needs about {formatBytes(file.size)} of free disk space of its own.</li>
              <li>It takes as long as downloading and uploading the film.</li>
              <li>Tracks the stream does not carry cannot be added: a film saved with one soundtrack has one.</li>
            </ul>
          </>
        ) : (
          <>
            <p style={text}>
              This writes the main film on this disc image to a new
              file, <code>{name}</code>, beside it. The picture, every soundtrack
              and every subtitle track are copied as they are: nothing is
              re-encoded, and the tracks are labelled with their languages.
            </p>
            <ul style={{ ...text, paddingLeft: '20px', margin: '10px 0' }}>
              <li>The new file is about the size of the film, up to {formatBytes(file.size)}, and is stored like any other file.</li>
              <li>While it works, the server needs that much free disk space of its own.</li>
              <li>It takes as long as downloading and uploading the film: for a UHD disc, hours.</li>
              <li>The disc image stays as it is. The disc's menus, extras and chapters are not carried over.</li>
            </ul>
          </>
        )}
        {running && (
          <Banner tone="info">
            {other ? <><code>{other}</code> is being converted now</> : 'Another film is being converted now'}
            {waiting ? `, with ${waiting}` : ''}. This one will wait its turn.
          </Banner>
        )}
        {stream && auto}
        <div style={buttons}>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={busy} onClick={start}>
            {busy ? 'Starting…' : failed ? 'Try again' : running ? 'Add to the queue' : 'Convert to MKV'}
          </Button>
        </div>
      </>
    )
  }

  return (
    <Modal title="Convert to MKV" subtitle={file.name} onClose={onClose} width={540} zIndex={zIndex}>
      {(error || startError) && <Banner tone="error" onDismiss={() => setError(null)}>{error || startError}</Banner>}
      {body}
      {status?.available && lately}
    </Modal>
  )
}
