import React, { useCallback, useEffect, useRef, useState } from 'react'
import { COLORS, FONT, Button, ErrorNote, Field, IconButton, Mark, Sheet, Wordmark, inputStyle, page, useWide } from './ui'
import { Icon } from './icons'
import { api } from './api'
import Timeline from './Timeline'
import Viewer from './Viewer'
import { AddToAlbums, AlbumGrid, AlbumView } from './Albums'
import Settings, { Setup } from './Settings'
import { uploadFiles } from './uploads'
import { followRun, outcomeText, startingRun } from './deletes'
import { DeleteSheet, DeleteStrip } from './Deletes'
import { sameAlbums } from './albums'

/* Where the app is, read from the address so Back works and a reload stays
   put: #/ is the timeline, #/albums, #/albums/<id>, #/settings. */
function useRoute() {
  const read = () => {
    const parts = window.location.hash.replace(/^#\/?/, '').split('/').filter(Boolean)
    if (parts[0] === 'albums') return { tab: 'albums', album: parts[1] || null }
    if (parts[0] === 'settings') return { tab: 'settings', album: null }
    return { tab: 'photos', album: null }
  }
  const [route, setRoute] = useState(read)
  useEffect(() => {
    const on = () => setRoute(read())
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])
  return route
}
const go = (path) => { window.location.hash = path }

const TABS = [
  { id: 'photos', label: 'Photos', icon: 'photos', path: '/' },
  { id: 'albums', label: 'Albums', icon: 'albums', path: '/albums' },
  { id: 'settings', label: 'Settings', icon: 'settings', path: '/settings' },
]

/* The first screen: the vault's password. The address is the one this page
   was opened at — the gallery is served by the vault it shows. */
function Connect({ onUnlocked }) {
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const submit = async (e) => {
    e.preventDefault()
    setBusy(true); setError('')
    try {
      await api.unlock(password)
      onUnlocked()
    } catch (err) {
      setError(err.code === 'WRONG_PASSWORD' ? 'That is not the vault\'s password.' : err.message)
      setBusy(false)
    }
  }
  return (
    <form onSubmit={submit} style={{ display: 'flex', flexDirection: 'column', gap: '18px' }}>
      <div>
        <h1 style={{ margin: 0, fontSize: '24px', fontWeight: 650, lineHeight: 1.2 }}>Connect to your vault</h1>
        <p style={{ margin: '8px 0 0', fontSize: '15px', lineHeight: 1.45, color: COLORS.textDim }}>
          Gallery shows the pictures already in a SAND Vault. It does not move or rename anything.</p>
      </div>
      <Field label="Vault address">
        <input readOnly value={window.location.origin} style={{ ...inputStyle, fontFamily: FONT.mono, fontSize: '15px', color: COLORS.textDim }} />
      </Field>
      <Field label="Vault password">
        <input type="password" autoFocus autoComplete="current-password" value={password}
          onChange={(e) => setPassword(e.target.value)} style={inputStyle} />
      </Field>
      <ErrorNote>{error}</ErrorNote>
      <Button type="submit" primary disabled={busy || !password}>{busy ? 'Connecting…' : 'Connect'}</Button>
    </form>
  )
}

function Welcome({ children }) {
  return (
    <div style={{ ...page, minHeight: '100%', display: 'flex', justifyContent: 'center' }}>
      <main style={{ width: '100%', maxWidth: '420px', padding: '56px 28px 28px', boxSizing: 'border-box', display: 'flex', flexDirection: 'column', gap: '28px' }}>
        <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', gap: '14px' }}>
          <Mark size={92} />
          <Wordmark size={24} />
        </div>
        {children}
      </main>
    </div>
  )
}

export default function App() {
  const wide = useWide()
  const route = useRoute()
  const [phase, setPhase] = useState('loading') // loading | locked | empty | setup | ready | error
  const [fatal, setFatal] = useState('')
  const [gallery, setGallery] = useState(null)
  const [timeline, setTimeline] = useState(null)
  const [epoch, setEpoch] = useState(0)       // bumps when the timeline's contents change
  const [version, setVersion] = useState(0)   // bumps when albums change
  const cache = useRef(new Map())
  const [selection, setSelection] = useState(() => new Map())
  const [viewer, setViewer] = useState(null)
  const [adding, setAdding] = useState(null)
  const [deleting, setDeleting] = useState(false) // the question before a selection is deleted
  const [erases, setErases] = useState([])        // deletes under way: { id, run, background, stopping }
  const following = useRef(new Set())
  const asking = useRef(false)
  const [upload, setUpload] = useState(null)
  const [notice, setNotice] = useState('')
  const picker = useRef(null)

  /* Any answer that says the vault has locked puts the password screen back. */
  const guard = useCallback((err) => {
    if (err?.status === 401) { setPhase('locked'); return true }
    return false
  }, [])

  const loadTimeline = useCallback(async () => {
    try {
      const tl = await api.timeline()
      cache.current = new Map()
      setTimeline(tl)
      setEpoch((n) => n + 1)
    } catch (err) { if (!guard(err)) setNotice(err.message) }
  }, [guard])

  /* What a delete changes: the timeline, and the albums' counts. */
  const refresh = useCallback(async () => {
    setVersion((n) => n + 1)
    try { setGallery(await api.gallery()) } catch { /* the next load says */ }
    loadTimeline()
  }, [loadTimeline])

  /* Follow a delete the vault is running until it ends, then say how it
     went. One started here is dismissed from the vault's list when it is
     over; one found already running is left for whoever started it. */
  const follow = useCallback(async (run, { background, mine }) => {
    if (following.current.has(run.id)) return
    following.current.add(run.id)
    setErases((list) => [...list, { id: run.id, run, background, stopping: false }])
    const final = await followRun(run.id, {
      list: api.deleteRuns,
      halt: guard,
      onProgress: (now) => setErases((list) => list.map((e) => (e.id === run.id ? { ...e, run: now } : e))),
    })
    following.current.delete(run.id)
    setErases((list) => list.filter((e) => e.id !== run.id))
    if (final === undefined) return
    if (final && mine) api.stopDelete(final.id).catch(() => {})
    setNotice(outcomeText(final))
    refresh()
  }, [guard, refresh])

  /* Deletes sent to the background outlive the page: pick up any still going. */
  const adoptDeletes = useCallback(async () => {
    try {
      const { runs = [] } = await api.deleteRuns()
      for (const run of runs) if (run.detached && !run.done) follow(run, { background: true, mine: false })
    } catch { /* nothing to show */ }
  }, [follow])

  const start = useCallback(async () => {
    try {
      const status = await api.status()
      if (!status.initialized) return setPhase('empty')
      if (!status.unlocked) return setPhase('locked')
      const g = await api.gallery()
      setGallery(g)
      if (!g.configured) return setPhase('setup')
      await loadTimeline()
      adoptDeletes()
      return setPhase('ready')
    } catch (err) {
      if (guard(err)) return undefined
      setFatal(err.message)
      return setPhase('error')
    }
  }, [guard, loadTimeline, adoptDeletes])

  useEffect(() => { start() }, [start])

  /* Albums are changed from elsewhere too — another device, or an Immich app
     on the same vault — and a page left open would go on showing the list it
     read when it started. So the list is read again when the page comes back
     into view and whenever Albums is opened. Only a list that differs is
     taken, so nothing redraws for nothing. */
  const shownAlbums = useRef(null)
  useEffect(() => { shownAlbums.current = gallery }, [gallery])
  const reloadAlbums = useCallback(async () => {
    try {
      const g = await api.gallery()
      if (sameAlbums(shownAlbums.current, g)) return
      setGallery(g)
      setVersion((n) => n + 1)
    } catch (err) { guard(err) }
  }, [guard])
  useEffect(() => {
    if (phase !== 'ready') return undefined
    const back = () => { if (document.visibilityState === 'visible') reloadAlbums() }
    document.addEventListener('visibilitychange', back)
    window.addEventListener('focus', back)
    return () => {
      document.removeEventListener('visibilitychange', back)
      window.removeEventListener('focus', back)
    }
  }, [phase, reloadAlbums])
  useEffect(() => {
    if (phase === 'ready' && route.tab === 'albums') reloadAlbums()
  }, [phase, route.tab, route.album, reloadAlbums])

  const albumsChanged = (view) => { setGallery(view); setVersion((n) => n + 1) }
  const toggle = (item) => setSelection((prev) => {
    const next = new Map(prev)
    if (next.has(item.id)) next.delete(item.id); else next.set(item.id, item)
    return next
  })
  const clearSelection = () => setSelection(new Map())

  const onFiles = async (e) => {
    const files = Array.from(e.target.files || [])
    e.target.value = ''
    if (!files.length) return
    const result = await uploadFiles(files, { largeThumbs: gallery.settings.large_thumbs, onProgress: setUpload })
    setUpload(null)
    const stored = result.total - result.failed.length
    setNotice(result.failed.length
      ? `${stored} stored, ${result.failed.length} not: ${result.failed[0].name} — ${result.failed[0].error}`
      : `${stored} ${stored === 1 ? 'picture' : 'pictures'} stored`)
    loadTimeline()
  }

  /* Hand pictures to the vault to erase, as one run. A selection's run opens
     in front, where it can be watched, cancelled or sent to the background;
     a single picture's goes straight to the background.

     The tap is answered here, before the vault is: the question and the
     viewer close and the delete is on screen as starting at once, and the
     run takes its place when the vault names it. A tap that shows nothing
     until a request comes back is a tap made twice. */
  const removeFiles = async (items) => {
    if (asking.current) return // a second tap while the first is being answered
    asking.current = true
    const background = items.length === 1
    const placeholder = { id: `starting-${Date.now()}`, run: startingRun(items.length), background, stopping: false }
    setErases((list) => [...list, placeholder])
    setDeleting(false); setViewer(null)
    try {
      const resp = await api.deletePictures(items.map((item) => item.id))
      clearSelection()
      if (resp.run) follow(resp.run, { background, mine: true })
      else { setNotice('Already deleted'); refresh() }
    } catch (err) {
      if (!guard(err)) setNotice(`Could not delete: ${err.message}`)
    } finally {
      asking.current = false
      setErases((list) => list.filter((e) => e.id !== placeholder.id))
    }
  }

  const stopDelete = async (id) => {
    setErases((list) => list.map((e) => (e.id === id ? { ...e, stopping: true } : e)))
    try { await api.stopDelete(id) } catch (err) {
      if (guard(err)) return
      // 404: it ended in the meantime, and the follower is about to say so.
      if (err.status !== 404) setNotice(`Could not cancel: ${err.message}`)
      setErases((list) => list.map((e) => (e.id === id ? { ...e, stopping: false } : e)))
    }
  }
  const setBackground = (id, background) =>
    setErases((list) => list.map((e) => (e.id === id ? { ...e, background } : e)))

  const removeFromAlbum = async () => {
    try {
      albumsChanged(await api.changeAlbum(route.album, { remove: [...selection.keys()] }))
      clearSelection()
    } catch (err) { if (!guard(err)) setNotice(err.message) }
  }

  const lock = async () => {
    try { await api.lock() } catch { /* locked either way */ }
    setPhase('locked')
  }

  useEffect(() => {
    if (!notice) return undefined
    const t = setTimeout(() => setNotice(''), 6000)
    return () => clearTimeout(t)
  }, [notice])
  // A selection belongs to the screen it was made on.
  useEffect(() => { clearSelection() }, [route.tab, route.album])

  if (phase === 'loading') return <div style={{ ...page, minHeight: '100%' }} />
  if (phase === 'locked') return <Welcome><Connect onUnlocked={start} /></Welcome>
  if (phase === 'setup') return <Welcome><Setup onDone={(g) => { setGallery(g); start() }} /></Welcome>
  if (phase === 'empty' || phase === 'error') {
    return (
      <Welcome>
        <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <h1 style={{ margin: 0, fontSize: '22px', fontWeight: 650 }}>{phase === 'empty' ? 'There is no vault here yet' : 'Gallery could not start'}</h1>
          {phase === 'empty'
            ? <p style={{ margin: 0, color: COLORS.textDim, lineHeight: 1.5 }}>Create one in <a href="/">SAND Vault</a> first, then come back.</p>
            : <ErrorNote>{fatal}</ErrorNote>}
          <Button onClick={start}>Try again</Button>
        </div>
      </Welcome>
    )
  }

  const selecting = selection.size > 0
  const front = erases.find((e) => !e.background)
  const openViewer = (items, index) => setViewer({ items, index })
  const title = TABS.find((t) => t.id === route.tab).label

  const uploadButton = (
    <button type="button" onClick={() => picker.current?.click()} disabled={!!upload} style={{
      height: '44px', padding: wide ? '0 18px' : 0, width: wide ? undefined : '44px', borderRadius: '10px', border: 0,
      background: COLORS.accentBright, color: COLORS.bg, fontSize: '14px', fontWeight: 650,
      display: 'flex', alignItems: 'center', justifyContent: 'center', gap: '8px', opacity: upload ? 0.6 : 1 }}
      aria-label="Upload pictures">
      <Icon name="upload" size={20} />{wide && 'Upload'}
    </button>
  )

  const bar = selecting ? (
    <header style={{ display: 'flex', alignItems: 'center', gap: '4px', minHeight: '60px', padding: '0 6px', background: COLORS.surfaceRaised, flexShrink: 0 }}>
      <IconButton icon="close" label="Cancel selection" onClick={clearSelection} />
      <span role="status" style={{ flex: 1, fontSize: '17px', fontWeight: 650, paddingLeft: '4px' }}>{selection.size} selected</span>
      <IconButton icon="albums" label="Add to album" onClick={() => setAdding([...selection.values()])} />
      {route.album && <IconButton icon="link" label="Remove from this album" onClick={removeFromAlbum} />}
      <IconButton icon="trash" label="Delete from vault" onClick={() => setDeleting(true)} />
    </header>
  ) : !wide && (
    <header style={{ display: 'flex', alignItems: 'center', gap: '10px', minHeight: '60px', padding: '0 10px 0 14px', flexShrink: 0 }}>
      <Mark /><Wordmark />
      <span style={{ flex: 1 }} />
      {uploadButton}
    </header>
  )

  const nav = (
    <nav aria-label="Main" style={wide
      ? { display: 'flex', flexDirection: 'column', gap: '4px' }
      : { display: 'flex', height: 'calc(64px + env(safe-area-inset-bottom))', paddingBottom: 'env(safe-area-inset-bottom)',
        flexShrink: 0, background: COLORS.surface, borderTop: `1px solid ${COLORS.border}` }}>
      {TABS.map((t) => {
        const active = t.id === route.tab
        return (
          <a key={t.id} href={`#${t.path}`} aria-current={active ? 'page' : undefined} style={wide
            ? { display: 'flex', alignItems: 'center', gap: '12px', minHeight: '44px', padding: '0 12px', borderRadius: '10px',
              background: active ? COLORS.surfaceRaised : 'transparent', color: active ? COLORS.accentBright : COLORS.text,
              textDecoration: 'none', fontSize: '15px', fontWeight: active ? 650 : 500 }
            : { flex: 1, display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', gap: '4px',
              color: active ? COLORS.accentBright : COLORS.textDim, textDecoration: 'none', fontSize: '12px', fontWeight: active ? 650 : 500 }}>
            <Icon name={t.icon} size={wide ? 20 : 22} />{t.label}
            {wide && t.id === 'photos' && timeline && (
              <span style={{ marginLeft: 'auto', fontSize: '12px', color: COLORS.textDim, fontWeight: 400 }}>{timeline.total.toLocaleString()}</span>
            )}
          </a>
        )
      })}
    </nav>
  )

  const body = (
    <>
      {route.tab === 'photos' && timeline && (
        <Timeline key={epoch} timeline={timeline} cache={cache.current} selection={selection} wide={wide}
          onOpen={openViewer} onToggle={toggle} />
      )}
      {route.tab === 'albums' && !route.album && (
        <AlbumGrid albums={gallery.albums} home={gallery.home} onOpen={(id) => go(`/albums/${id}`)} onNew={() => setAdding([])} />
      )}
      {route.tab === 'albums' && route.album && (
        <AlbumView key={route.album} id={route.album} version={version} selection={selection} onOpen={openViewer} onToggle={toggle}
          onBack={() => go('/albums')} onChanged={albumsChanged} onDeleted={(view) => { albumsChanged(view); go('/albums') }} />
      )}
      {route.tab === 'settings' && (
        <Settings key={version} gallery={gallery} onLock={lock} onSaved={(view) => { albumsChanged(view); loadTimeline() }} />
      )}
    </>
  )

  return (
    <div style={{ ...page, height: '100%', display: 'flex', flexDirection: wide ? 'row' : 'column' }}>
      {wide && (
        <aside style={{ width: '240px', flexShrink: 0, boxSizing: 'border-box', padding: '18px 12px', background: '#0d1320',
          borderRight: `1px solid ${COLORS.border}`, display: 'flex', flexDirection: 'column', gap: '18px', overflowY: 'auto' }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '10px', padding: '0 8px' }}><Mark size={36} /><Wordmark size={16} /></div>
          {nav}
          {gallery.albums.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '2px' }}>
              <h2 style={{ margin: 0, padding: '0 12px 6px', fontSize: '12px', fontWeight: 650, letterSpacing: '0.08em', textTransform: 'uppercase', color: COLORS.textDim }}>Albums</h2>
              {gallery.albums.slice(0, 12).map((a) => (
                <a key={a.id} href={`#/albums/${a.id}`} style={{ display: 'flex', alignItems: 'center', gap: '10px', minHeight: '40px', padding: '0 12px',
                  borderRadius: '10px', color: COLORS.text, textDecoration: 'none', fontSize: '14px',
                  background: route.album === a.id ? COLORS.surfaceRaised : 'transparent' }}>
                  <span style={{ flex: 1, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{a.name}</span>
                  <span style={{ fontSize: '12px', color: COLORS.textDim }}>{a.count}</span>
                </a>
              ))}
            </div>
          )}
        </aside>
      )}
      <div style={{ flex: 1, minWidth: 0, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
        {bar}
        {wide && !selecting && (
          <header style={{ display: 'flex', alignItems: 'center', gap: '12px', padding: '14px 24px 6px', flexShrink: 0 }}>
            <h1 style={{ margin: 0, fontSize: '22px', fontWeight: 650, flex: 1 }}>{title}</h1>
            {uploadButton}
          </header>
        )}
        {upload && (
          <div role="status" style={{ display: 'flex', alignItems: 'center', gap: '10px', margin: '0 12px 6px', padding: '0 12px', minHeight: '44px',
            borderRadius: '10px', background: COLORS.surface, border: `1px solid ${COLORS.border}`, fontSize: '13px', flexShrink: 0 }}>
            <span style={{ color: COLORS.info }}><Icon name="upload" size={20} /></span>
            <span style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
              Uploading {Math.min(upload.done + 1, upload.total)} of {upload.total}{upload.current ? ` · ${upload.current}` : ''}</span>
            <span aria-hidden="true" style={{ width: '72px', height: '4px', borderRadius: '2px', background: COLORS.border, overflow: 'hidden' }}>
              <span style={{ display: 'block', height: '100%', background: COLORS.info, width: `${Math.round((upload.done / upload.total) * 100)}%` }} />
            </span>
          </div>
        )}
        {erases.filter((e) => e.background).map((e) => (
          <DeleteStrip key={e.id} entry={e} onShow={() => setBackground(e.id, false)} onStop={() => stopDelete(e.id)} />
        ))}
        <main id="gallery-scroll" style={{ flex: 1, minHeight: 0, overflowY: 'auto', padding: wide ? '0 12px 0 10px' : 0 }}>
          {!wide && !selecting && route.tab !== 'photos' && !route.album && (
            <h1 style={{ margin: 0, padding: '6px 14px 12px', fontSize: '22px', fontWeight: 650 }}>{title}</h1>
          )}
          {body}
        </main>
        {!wide && nav}
      </div>

      <input ref={picker} type="file" multiple accept="image/*,video/*,.heic,.heif" onChange={onFiles} hidden />

      {viewer && (
        <Viewer items={viewer.items} index={viewer.index} albums={gallery.albums} largeThumbs={gallery.settings.large_thumbs}
          wide={wide} version={version} onClose={() => setViewer(null)}
          onStep={(by) => setViewer((v) => {
            const index = v.index + by
            return index < 0 || index >= v.items.length ? v : { ...v, index }
          })}
          onAddToAlbum={setAdding}
          onOpenAlbum={(id) => {
            // The viewer's step in the history becomes the album's, so Back
            // from the album returns to where the picture was opened from.
            window.history.replaceState(null, '', `#/albums/${id}`)
            window.dispatchEvent(new HashChangeEvent('hashchange'))
            setViewer(null)
          }}
          onDelete={(item) => removeFiles([item])} />
      )}
      {adding && (
        <AddToAlbums items={adding} albums={gallery.albums} wide={wide} onClose={() => setAdding(null)}
          onChanged={(view) => { albumsChanged(view); clearSelection() }} />
      )}
      {deleting && (
        <Sheet title={`Delete ${selection.size} from the vault?`} onClose={() => setDeleting(false)} wide={wide}>
          <p style={{ margin: 0, fontSize: '14px', lineHeight: 1.5, color: COLORS.textDim }}>
            This erases the files themselves, from every cloud, and takes them out of every album. It cannot be undone.</p>
          <Button danger onClick={() => removeFiles([...selection.values()])}>Delete</Button>
        </Sheet>
      )}
      {front && (
        <DeleteSheet entry={front} wide={wide} onBackground={() => setBackground(front.id, true)} onStop={() => stopDelete(front.id)} />
      )}
      {notice && (
        <p role="status" style={{ position: 'fixed', left: '50%', bottom: wide ? '24px' : '84px', transform: 'translateX(-50%)', margin: 0, zIndex: 20,
          maxWidth: 'calc(100% - 32px)', padding: '10px 16px', borderRadius: '10px', background: COLORS.surfaceRaised,
          border: `1px solid ${COLORS.borderBright}`, fontSize: '14px', boxShadow: '0 6px 24px rgba(0,0,0,0.5)' }}>{notice}</p>
      )}
    </div>
  )
}
