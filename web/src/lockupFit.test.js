import { test } from 'node:test'
import assert from 'node:assert/strict'
import { MIN_SCALE, SLACK, fitLockup } from './lockupFit.js'

const MARK = 42

test('with room for everything, nothing changes', () => {
  assert.deepEqual(fitLockup({ room: 184, mark: MARK, name: 93 }), { scale: 1, mark: true })
  // Exactly enough, slack included, is enough.
  assert.deepEqual(fitLockup({ room: MARK + 93 + SLACK, mark: MARK, name: 93 }), { scale: 1, mark: true })
})

test('short by a little, the name is set smaller beside the mark', () => {
  const fit = fitLockup({ room: 132, mark: MARK, name: 100 })
  assert.equal(fit.mark, true)
  assert.equal(fit.scale, 0.88)
})

test('a fitted name really fits', () => {
  for (let room = 60; room < 220; room++) {
    for (const name of [73, 93, 105, 120]) {
      const fit = fitLockup({ room, mark: MARK, name })
      if (fit.scale === MIN_SCALE && !fit.mark) continue // the floor: see below
      const used = (fit.mark ? MARK : 0) + name * fit.scale
      assert.ok(used <= room, `room ${room}, name ${name}: ${used} wide`)
    }
  }
})

test('short by a lot, the mark goes and the name stays whole', () => {
  // A 320px phone inside the app: 92px, for a 42px mark and a 73px name.
  assert.deepEqual(fitLockup({ room: 92, mark: MARK, name: 73 }), { scale: 1, mark: false })
})

test('the mark is dropped rather than the name set below the floor', () => {
  const justAbove = fitLockup({ room: MARK + SLACK + 100 * MIN_SCALE, mark: MARK, name: 100 })
  assert.deepEqual(justAbove, { scale: MIN_SCALE, mark: true })
  const justBelow = fitLockup({ room: MARK + SLACK + 100 * MIN_SCALE - 1, mark: MARK, name: 100 })
  assert.equal(justBelow.mark, false)
  assert.ok(justBelow.scale > MIN_SCALE)
})

test('the name alone is never set below the floor either', () => {
  assert.deepEqual(fitLockup({ room: 40, mark: MARK, name: 100 }), { scale: MIN_SCALE, mark: false })
})

test('scale never passes full size, and comes in whole hundredths', () => {
  assert.equal(fitLockup({ room: 1000, mark: MARK, name: 80 }).scale, 1)
  const { scale } = fitLockup({ room: 131, mark: MARK, name: 97 })
  assert.equal(scale, Math.round(scale * 100) / 100)
})

test('nothing measured yet draws it whole', () => {
  for (const sizes of [{ room: 0, mark: MARK, name: 93 }, { room: 150, mark: MARK, name: 0 }, { room: NaN, mark: MARK, name: NaN }]) {
    assert.deepEqual(fitLockup(sizes), { scale: 1, mark: true })
  }
})
