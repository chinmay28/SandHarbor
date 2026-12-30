import { test } from 'node:test'
import assert from 'node:assert/strict'
import { sameAlbums } from './albums.js'

const album = (over = {}) => ({ id: 'a1', name: 'Tahoe', count: 2, cover: 'f1', created: '2026-12-01T00:00:00Z', updated: '2026-12-02T00:00:00Z', ...over })
const view = (...albums) => ({ configured: true, root: '/Photos', albums })

test('the same albums read twice are not news', () => {
  assert.equal(sameAlbums(view(album()), view(album())), true)
  assert.equal(sameAlbums(view(), view()), true)
  assert.equal(sameAlbums(view(), { configured: true }), true)
})

test('an album made, deleted, renamed, filled or re-covered elsewhere is news', () => {
  const before = view(album())
  assert.equal(sameAlbums(before, view(album(), album({ id: 'a2', name: 'Family' }))), false)
  assert.equal(sameAlbums(before, view()), false)
  assert.equal(sameAlbums(before, view(album({ name: 'Tahoe 2026' }))), false)
  assert.equal(sameAlbums(before, view(album({ count: 3 }))), false)
  assert.equal(sameAlbums(before, view(album({ cover: 'f2' }))), false)
  assert.equal(sameAlbums(before, view(album({ updated: '2026-12-03T00:00:00Z' }))), false)
})

test('the order the albums come in is part of how they look', () => {
  const a = album(), b = album({ id: 'a2', name: 'Family' })
  assert.equal(sameAlbums(view(a, b), view(b, a)), false)
})

test('no answer is the same only as no answer', () => {
  assert.equal(sameAlbums(null, null), true)
  assert.equal(sameAlbums(null, view()), false)
  assert.equal(sameAlbums(view(), null), false)
})
