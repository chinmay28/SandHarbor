import React, { useEffect, useState } from 'react'
import { COLORS, FONT, Button, ErrorNote, Field, IconButton, Sheet, inputStyle } from './ui'
import { Icon } from './icons'
import { api } from './api'
import { Days, layoutFor, useWidth } from './Grid'

function Cover({ id, radius = 14 }) {
  const [failed, setFailed] = useState(false)
  return (
    <span style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', width: '100%', aspectRatio: '1 / 1',
      borderRadius: `${radius}px`, background: COLORS.surfaceRaised, overflow: 'hidden', color: COLORS.textMuted }}>
      {id && !failed
        ? <img src={api.thumbURL(id)} alt="" loading="lazy" onError={() => setFailed(true)} style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
        : <Icon name="albums" size={28} />}
    </span>
  )
}

const count = (n) => `${n} ${n === 1 ? 'item' : 'items'}`

/* Every album, newest change first. */
export function AlbumGrid({ albums, home, onOpen, onNew }) {
  return (
    <div style={{ padding: '4px 14px 24px', display: 'flex', flexDirection: 'column', gap: '18px' }}>
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(150px, 1fr))', gap: '18px 12px' }}>
        <button type="button" onClick={onNew} style={{ display: 'flex', flexDirection: 'column', gap: '8px', padding: 0, border: 0,
          background: 'none', color: COLORS.accentBright, textAlign: 'left', fontSize: '15px', fontWeight: 600 }}>
          <span style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', width: '100%', aspectRatio: '1 / 1',
            borderRadius: '14px', border: `1px dashed ${COLORS.accentBright}`, boxSizing: 'border-box' }}><Icon name="plus" size={30} /></span>
          New album
        </button>
        {albums.map((a) => (
          <button key={a.id} type="button" onClick={() => onOpen(a.id)} style={{ display: 'flex', flexDirection: 'column', gap: '8px',
            padding: 0, border: 0, background: 'none', color: COLORS.text, textAlign: 'left' }}>
            <Cover id={a.cover} />
            <span style={{ display: 'flex', flexDirection: 'column', gap: '2px' }}>
              <span style={{ fontSize: '15px', fontWeight: 600 }}>{a.name}</span>
              <span style={{ fontSize: '13px', color: COLORS.textDim }}>{count(a.count)}</span>
            </span>
          </button>
        ))}
      </div>
      <p style={{ margin: 0, display: 'flex', gap: '10px', alignItems: 'center', padding: '10px 12px', borderRadius: '10px',
        background: COLORS.surface, border: `1px solid ${COLORS.border}`, fontSize: '12px', lineHeight: 1.45, color: COLORS.textDim }}>
        <span style={{ color: COLORS.info }}><Icon name="link" size={18} /></span>
        <span>An album is a list of links. Pictures stay in their folders; the list is saved in{' '}
          <span style={{ fontFamily: FONT.mono, color: COLORS.text, wordBreak: 'break-all' }}>
            {home === '/' ? '' : home}/.sand-gallery/gallery.json</span>
        </span>
      </p>
    </div>
  )
}

/* One album: its pictures by date, and the things done to an album. */
export function AlbumView({ id, version, selection, onOpen, onToggle, onBack, onChanged, onDeleted }) {
  const [data, setData] = useState(null)
  const [error, setError] = useState('')
  const [renaming, setRenaming] = useState(false)
  const [name, setName] = useState('')
  const [confirming, setConfirming] = useState(false)
  const [ref, width] = useWidth()

  useEffect(() => {
    let live = true
    api.albumItems(id).then((d) => { if (live) { setData(d); setName(d.album.name) } }).catch((e) => live && setError(e.message))
    return () => { live = false }
  }, [id, version])

  const rename = async (e) => {
    e.preventDefault()
    try {
      onChanged(await api.updateAlbum(id, { name }))
      setRenaming(false)
    } catch (err) { setError(err.message) }
  }
  const remove = async () => {
    try { onDeleted(await api.deleteAlbum(id)) } catch (err) { setError(err.message) }
  }

  return (
    <div ref={ref}>
      <header style={{ display: 'flex', alignItems: 'center', gap: '4px', padding: '4px 6px' }}>
        <IconButton icon="back" label="Back to albums" onClick={onBack} />
        <div style={{ flex: 1, minWidth: 0 }}>
          <h2 style={{ margin: 0, fontSize: '20px', fontWeight: 650, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
            {data?.album.name || 'Album'}</h2>
          {data && <span style={{ fontSize: '13px', color: COLORS.textDim }}>{count(data.album.count)}</span>}
        </div>
        <IconButton icon="edit" label="Rename album" onClick={() => setRenaming(true)} />
        <IconButton icon="trash" label="Delete album" onClick={() => setConfirming(true)} />
      </header>
      <div style={{ padding: error ? '0 14px 8px' : 0 }}><ErrorNote>{error}</ErrorNote></div>
      {data && data.items.length === 0 && (
        <p style={{ padding: '48px 24px', textAlign: 'center', color: COLORS.textDim, margin: 0, lineHeight: 1.5 }}>
          Nothing in this album yet. Select pictures in Photos and choose Add to album.</p>
      )}
      {data && width > 0 && <Days items={data.items} layout={layoutFor(width)} selection={selection} onOpen={onOpen} onToggle={onToggle} />}

      {renaming && (
        <Sheet title="Rename album" onClose={() => setRenaming(false)} wide>
          <form onSubmit={rename} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            <Field label="Name"><input autoFocus value={name} onChange={(e) => setName(e.target.value)} style={inputStyle} /></Field>
            <Button type="submit" primary disabled={!name.trim()}>Rename</Button>
          </form>
        </Sheet>
      )}
      {confirming && (
        <Sheet title="Delete this album?" onClose={() => setConfirming(false)} wide>
          <p style={{ margin: 0, fontSize: '14px', lineHeight: 1.5, color: COLORS.textDim }}>
            Only the album goes. Its pictures stay in the vault, in their folders and in any other album.</p>
          <Button danger onClick={remove}>Delete album</Button>
        </Sheet>
      )}
    </div>
  )
}

/* Choosing albums for some pictures: any number, and a new one if wanted. */
export function AddToAlbums({ items, albums, wide, onClose, onChanged }) {
  const ids = items.map((i) => i.id)
  const [chosen, setChosen] = useState(() => new Set())
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const toggle = (id) => setChosen((prev) => {
    const next = new Set(prev)
    if (next.has(id)) next.delete(id); else next.add(id)
    return next
  })

  const save = async () => {
    setBusy(true); setError('')
    try {
      let view = null
      if (name.trim()) view = await api.createAlbum(name, ids)
      for (const id of chosen) view = await api.changeAlbum(id, { add: ids })
      if (view) onChanged(view)
      onClose()
    } catch (err) {
      setError(err.message)
      setBusy(false)
    }
  }

  const n = items.length
  return (
    <Sheet title={n === 0 ? 'New album' : `Add ${n} ${n === 1 ? 'picture' : 'pictures'} to albums`} onClose={onClose} wide={wide}>
      <p style={{ margin: 0, fontSize: '13px', lineHeight: 1.45, color: COLORS.textDim }}>
        A picture can be in as many albums as you like. The file stays in its folder in the vault.</p>
      <Field label="New album">
        <input value={name} onChange={(e) => setName(e.target.value)} placeholder="Name a new album" style={inputStyle} />
      </Field>
      <div style={{ display: 'flex', flexDirection: 'column' }}>
        {n > 0 && albums.map((a) => (
          <label key={a.id} style={{ display: 'flex', alignItems: 'center', gap: '12px', minHeight: '56px', color: COLORS.text }}>
            <span style={{ width: '44px', flexShrink: 0 }}><Cover id={a.cover} radius={10} /></span>
            <span style={{ display: 'flex', flexDirection: 'column', gap: '2px', flex: 1, minWidth: 0 }}>
              <span style={{ fontSize: '16px' }}>{a.name}</span>
              <span style={{ fontSize: '12px', color: COLORS.textDim }}>{count(a.count)}</span>
            </span>
            <input type="checkbox" checked={chosen.has(a.id)} onChange={() => toggle(a.id)}
              style={{ width: '22px', height: '22px', accentColor: COLORS.accentBright, margin: '0 4px 0 0' }} />
          </label>
        ))}
      </div>
      <ErrorNote>{error}</ErrorNote>
      <Button primary wide disabled={busy || (!name.trim() && chosen.size === 0)} onClick={save}>{busy ? 'Saving…' : 'Done'}</Button>
    </Sheet>
  )
}
