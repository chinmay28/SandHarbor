import { test } from 'node:test'
import assert from 'node:assert/strict'
import { formatLeft, isRestrictedError, restrictAction, restrictedStatusLine, secondsLeft } from './restricted.js'

test('secondsLeft counts down from when the status arrived', () => {
  const status = { open: true, seconds_left: 600 }
  assert.equal(secondsLeft(status, 1000, 1000), 600)
  assert.equal(secondsLeft(status, 1000, 61_000), 540)
  assert.equal(secondsLeft(status, 1000, 10_000_000), 0)
})

test('secondsLeft is zero while closed', () => {
  assert.equal(secondsLeft({ open: false }, 0, 0), 0)
  assert.equal(secondsLeft(null, 0, 0), 0)
})

test('formatLeft says it briefly', () => {
  assert.equal(formatLeft(0), 'closing')
  assert.equal(formatLeft(40), '40 s')
  assert.equal(formatLeft(61), '2 min')
  assert.equal(formatLeft(15 * 60), '15 min')
  assert.equal(formatLeft(60 * 60), '1 h')
  assert.equal(formatLeft(65 * 60), '1 h 5 min')
})

test('isRestrictedError knows its code and nothing else', () => {
  assert.equal(isRestrictedError({ code: 'RESTRICTED' }), true)
  assert.equal(isRestrictedError({ code: 'LOCKED' }), false)
  assert.equal(isRestrictedError(null), false)
})

test('restrictAction offers to restrict what is not', () => {
  const a = restrictAction({ restricted: false, kind: 'file' })
  assert.equal(a.on, true)
  assert.equal(a.disabled, false)
  assert.match(a.label, /Restrict this file/)
  assert.match(restrictAction({ restricted: false, kind: 'folder' }).label, /folder/)
})

test('restrictAction offers to unrestrict what is marked itself', () => {
  const a = restrictAction({ restricted: true, byFolder: false, kind: 'folder' })
  assert.equal(a.on, false)
  assert.equal(a.disabled, false)
  assert.match(a.label, /Unrestrict this folder/)
})

test('restrictAction points at the folder when that is what restricts it', () => {
  const a = restrictAction({ restricted: true, byFolder: true, kind: 'file' })
  assert.equal(a.disabled, true)
  assert.match(a.hint, /folder it is in/)
})

test('restrictedStatusLine', () => {
  assert.equal(restrictedStatusLine(null), null)
  assert.equal(restrictedStatusLine({ configured: false }), 'Not set')
  assert.equal(restrictedStatusLine({ configured: true, open: true }), 'Open now')
  assert.equal(restrictedStatusLine({ configured: true, open: false }), 'Closed')
})
