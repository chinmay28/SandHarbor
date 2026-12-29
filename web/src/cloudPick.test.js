import { test } from 'node:test'
import assert from 'node:assert/strict'
import { isAvailable, pickAll, pickAvailable, samePick } from './cloudPick.js'

const clouds = [
  { id: 'a', online: true },
  { id: 'b', online: false },
  { id: 'c', online: true },
  { id: 'd', online: true },
]

test('pickAll takes every cloud in the order they are listed', () => {
  assert.deepEqual(pickAll(clouds), ['a', 'b', 'c', 'd'])
})

test('pickAll keeps what was picked where it was and adds the rest behind', () => {
  assert.deepEqual(pickAll(clouds, ['d', 'b']), ['d', 'b', 'a', 'c'])
})

test('pickAll drops ids that are not connected, and repeats', () => {
  assert.deepEqual(pickAll(clouds, ['gone', 'c', 'c']), ['c', 'a', 'b', 'd'])
})

test('pickAll stops at the cap, keeping the earlier picks', () => {
  assert.deepEqual(pickAll(clouds, ['d'], 2), ['d', 'a'])
  assert.deepEqual(pickAll(clouds, [], 0), [])
  assert.deepEqual(pickAll(clouds, [], -1), [])
})

test('pickAvailable takes only the clouds that are answering', () => {
  assert.deepEqual(pickAvailable(clouds), ['a', 'c', 'd'])
})

test('pickAvailable drops a pick that has gone dark and keeps the order of the rest', () => {
  assert.deepEqual(pickAvailable(clouds, ['b', 'd']), ['d', 'a', 'c'])
})

test('pickAvailable stops at the cap', () => {
  assert.deepEqual(pickAvailable(clouds, ['c'], 2), ['c', 'a'])
})

test('an empty or missing list picks nothing', () => {
  assert.deepEqual(pickAll([]), [])
  assert.deepEqual(pickAll(undefined, ['a']), [])
  assert.deepEqual(pickAvailable(null), [])
})

test('isAvailable is reachability', () => {
  assert.equal(isAvailable({ online: true }), true)
  assert.equal(isAvailable({ online: false }), false)
  assert.equal(isAvailable({}), false)
  assert.equal(isAvailable(null), false)
})

test('samePick compares ids in order', () => {
  assert.equal(samePick(['a', 'b'], ['a', 'b']), true)
  assert.equal(samePick(['a', 'b'], ['b', 'a']), false)
  assert.equal(samePick(['a'], ['a', 'b']), false)
  assert.equal(samePick(), true)
})
