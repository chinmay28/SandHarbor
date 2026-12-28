import test from 'node:test'
import assert from 'node:assert/strict'

import { sortFolders } from './view.js'

const stats = {
  April: { files: 2, bytes: 500, modified_at: '2026-04-30T10:00:00Z' },
  December: { files: 9, bytes: 100, modified_at: '2026-12-24T10:00:00Z' },
  January: { files: 1, bytes: 900, modified_at: '2026-01-02T10:00:00Z' },
}
const folders = ['December', 'April', 'Empty', 'January']

test('folders sort by name, numbers read as numbers', () => {
  assert.deepEqual(sortFolders(['clip10', 'clip2', 'Alpha'], { key: 'name', dir: 'asc' }), ['Alpha', 'clip2', 'clip10'])
  assert.deepEqual(sortFolders(folders, { key: 'name', dir: 'desc' }, stats), ['January', 'Empty', 'December', 'April'])
  // A folder has no kind, so that reads as its name.
  assert.deepEqual(sortFolders(folders, { key: 'kind', dir: 'asc' }, stats), ['April', 'December', 'Empty', 'January'])
})

test('folders sort by the newest file under them, which puts months in order', () => {
  assert.deepEqual(sortFolders(folders, { key: 'modified', dir: 'desc' }, stats), ['December', 'April', 'January', 'Empty'])
  assert.deepEqual(sortFolders(folders, { key: 'modified', dir: 'asc' }, stats), ['Empty', 'January', 'April', 'December'])
})

test('folders sort by what is under them, an empty one weighing nothing', () => {
  assert.deepEqual(sortFolders(folders, { key: 'size', dir: 'desc' }, stats), ['January', 'April', 'December', 'Empty'])
  assert.deepEqual(sortFolders(folders, { key: 'size', dir: 'asc' }, stats), ['Empty', 'December', 'April', 'January'])
})

test('folders that tie, or a listing that says nothing of them, fall back to names A to Z', () => {
  assert.deepEqual(sortFolders(['b', 'a', 'c'], { key: 'size', dir: 'desc' }), ['a', 'b', 'c'])
  assert.deepEqual(sortFolders(['b', 'a'], { key: 'modified', dir: 'desc' }, { a: { bytes: 1 }, b: { bytes: 2 } }), ['a', 'b'])
  assert.deepEqual(sortFolders(undefined, { key: 'size', dir: 'asc' }), [])
})
