import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  MAX_PAGE, PAGE_SIZE, folderTotals, follows, isPartial, mergePage, nextOffset, pageQuery, reloadLimit,
} from './paging.js'

const file = (id, extra = {}) => ({ id, name: `${id}.jpg`, size: 1, ...extra })

const first = () => ({
  path: '/roll',
  folders: ['sub'],
  files: [file('a'), file('b')],
  thumbs: ['a'],
  movies: { a: { title: 'A' } },
  page: { offset: 0, total: 5, bytes: 50, clouds: 3, sort: 'name' },
})

const second = (over = {}) => ({
  path: '/roll',
  folders: [],
  files: [file('c'), file('d')],
  thumbs: ['d'],
  unreachable: { c: { machines: ['pi'] } },
  page: { offset: 2, total: 6, bytes: 60, clouds: 4, sort: 'name' },
  ...over,
})

test('a page query names the order and leaves a zero offset out', () => {
  assert.equal(pageQuery({ sort: 'size', dir: 'desc' }).toString(), `limit=${PAGE_SIZE}&sort=size&order=desc`)
  assert.equal(pageQuery({ offset: 600, limit: 300 }).toString(), 'offset=600&limit=300&sort=name&order=asc')
})

test('a listing is partial only while some of its files are still to come', () => {
  assert.equal(isPartial(null), false)
  assert.equal(isPartial({ files: [file('a')] }), false, 'a whole listing has no page')
  assert.equal(isPartial(first()), true)
  assert.equal(isPartial({ ...first(), page: { ...first().page, total: 2 } }), false)
  assert.equal(nextOffset(first()), 2)
})

test('a reload asks for as many as are drawn, a page at least and a request at most', () => {
  assert.equal(reloadLimit(null), PAGE_SIZE)
  assert.equal(reloadLimit({ files: [file('a')] }), PAGE_SIZE)
  assert.equal(reloadLimit({ files: Array.from({ length: PAGE_SIZE + 1 }, (_, i) => file(i)) }), 2 * PAGE_SIZE)
  assert.equal(reloadLimit({ files: Array.from({ length: MAX_PAGE * 2 }, (_, i) => file(i)) }), MAX_PAGE)
})

test('the next page joins the files and everything said about them', () => {
  const got = mergePage(first(), second())
  assert.deepEqual(got.files.map((f) => f.id), ['a', 'b', 'c', 'd'])
  assert.deepEqual(got.folders, ['sub'], 'the folders came with the first page')
  assert.deepEqual(got.thumbs, ['a', 'd'])
  assert.deepEqual(Object.keys(got.movies), ['a'])
  assert.deepEqual(Object.keys(got.unreachable), ['c'])
  assert.equal(got.page.total, 6, 'the newest totals win')
  assert.equal(got.page.offset, 0, 'the listing still starts where it started')
})

test('a page that does not follow is dropped', () => {
  const base = first()
  for (const stale of [
    second({ path: '/elsewhere' }),
    second({ page: { ...second().page, sort: 'size' } }),
    second({ page: { ...second().page, desc: true } }),
    second({ page: { ...second().page, offset: 4 } }),
  ]) {
    assert.equal(follows(base, stale), false)
    assert.equal(mergePage(base, stale), base)
  }
})

test('a file already drawn is not drawn twice', () => {
  const got = mergePage(first(), second({ files: [file('b'), file('c')] }))
  assert.deepEqual(got.files.map((f) => f.id), ['a', 'b', 'c'])
})

test('totals come from the server when paged and from the rows when whole', () => {
  assert.equal(folderTotals(null), null)
  assert.deepEqual(folderTotals(first()), { folders: 1, files: 5, bytes: 50, clouds: 3 })
  const whole = {
    folders: [],
    files: [
      file('a', { size: 4, shards: [{ provider_id: 'x' }, { provider_id: 'y' }] }),
      file('b', { size: 6, shards: [{ provider_id: 'y' }, {}] }),
    ],
  }
  assert.deepEqual(folderTotals(whole), { folders: 0, files: 2, bytes: 10, clouds: 2 })
})
