import { test } from 'node:test'
import assert from 'node:assert/strict'
import { MAX_SCALE, REST, TAP_SCALE, clamp, clampScale, gesture, pinch, toggle, zoomAbout } from './zoom.js'

const near = (a, b) => assert.ok(Math.abs(a - b) < 1e-9, `${a} is not ${b}`)
const box = { width: 400, height: 800 }
const size = { width: 400, height: 300 } // a landscape picture in a tall box

test('scale stays between the whole picture and the limit', () => {
  assert.equal(clampScale(0.3), 1)
  assert.equal(clampScale(3), 3)
  assert.equal(clampScale(50), MAX_SCALE)
})

test('at rest a picture cannot be dragged at all', () => {
  assert.deepEqual(clamp({ scale: 1, x: 90, y: -40 }, size, box), { scale: 1, x: 0, y: 0 })
})

test('enlarged, it drags until its edge meets the edge of the box', () => {
  // At 2x: 800 wide in 400 → 200 either way; 600 tall in 800 → still centred.
  assert.deepEqual(clamp({ scale: 2, x: 500, y: 70 }, size, box), { scale: 2, x: 200, y: 0 })
  assert.deepEqual(clamp({ scale: 2, x: -500, y: 0 }, size, box), { scale: 2, x: -200, y: 0 })
  // At 4x it is taller than the box too: 1200 in 800 → 200 either way.
  assert.deepEqual(clamp({ scale: 4, x: 0, y: -900 }, size, box), { scale: 4, x: 0, y: -200 })
})

test('zooming keeps what is under the point under it', () => {
  const view = { scale: 2, x: 30, y: -10 }
  const point = { x: 120, y: 80 }
  const inPicture = (v) => ({ x: (point.x - v.x) / v.scale, y: (point.y - v.y) / v.scale })
  const before = inPicture(view)
  const after = inPicture(zoomAbout(view, 5, point))
  near(after.x, before.x)
  near(after.y, before.y)
  // About the centre, an untouched picture stays centred.
  assert.deepEqual(zoomAbout(REST, 3, { x: 0, y: 0 }), { scale: 3, x: 0, y: 0 })
  assert.equal(zoomAbout(REST, 99, { x: 0, y: 0 }).scale, MAX_SCALE)
})

test('a pinch grows the picture by as much as the fingers spread', () => {
  const from = [{ x: -50, y: 0 }, { x: 50, y: 0 }]
  const out = pinch(REST, from, [{ x: -100, y: 0 }, { x: 100, y: 0 }])
  assert.deepEqual(out, { scale: 2, x: 0, y: 0 })
  // Two fingers moving together carry the picture and do not resize it.
  const carried = pinch({ scale: 2, x: 0, y: 0 }, from, [{ x: -20, y: 40 }, { x: 80, y: 40 }])
  assert.deepEqual(carried, { scale: 2, x: 30, y: 40 })
  // Fingers on one spot say nothing.
  const same = [{ x: 1, y: 1 }, { x: 1, y: 1 }]
  assert.deepEqual(pinch(REST, same, from), REST)
})

test('a double tap goes closer where it landed, then back', () => {
  const closer = toggle(REST, { x: 100, y: -50 })
  assert.equal(closer.scale, TAP_SCALE)
  near(closer.x, 100 - 100 * TAP_SCALE)
  assert.deepEqual(toggle(closer, { x: 0, y: 0 }), REST)
})

test('a finger down and up is a tap, a swipe, or nothing', () => {
  assert.equal(gesture(2, -3, 120), 'tap')
  assert.equal(gesture(2, -3, 900), null) // a long press is not a tap
  assert.equal(gesture(90, 10, 200), 'newer')
  assert.equal(gesture(-90, 10, 200), 'older')
  assert.equal(gesture(70, 80, 200), null) // mostly downward
  assert.equal(gesture(30, 0, 200), null)  // not far enough
})
