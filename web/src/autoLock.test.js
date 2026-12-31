import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  autoLockFromInput, autoLockPresets, autoLockProblem, autoLockStatusLine,
  autoLockToInput, formatAutoLock,
} from './autoLock.js'

const view = {
  idle_timeout_seconds: 1800, custom: false, server_seconds: 1800,
  min_seconds: 60, max_seconds: 86400,
}

test('a length reads in the units a person would say it in', () => {
  assert.equal(formatAutoLock(60), '1 minute')
  assert.equal(formatAutoLock(1800), '30 minutes')
  assert.equal(formatAutoLock(3600), '1 hour')
  assert.equal(formatAutoLock(5400), '1 hour 30 minutes')
  assert.equal(formatAutoLock(86400), '1 day')
  assert.equal(formatAutoLock(720 * 3600), '30 days')
  assert.equal(formatAutoLock(90), '1 minute 30 seconds')
  assert.equal(formatAutoLock(0), '')
  assert.equal(formatAutoLock(undefined), '')
})

test('the settings line says whose timeout is in effect', () => {
  assert.equal(autoLockStatusLine(null), null)
  assert.equal(autoLockStatusLine(view), '30 minutes · server default')
  assert.equal(
    autoLockStatusLine({ ...view, idle_timeout_seconds: 14400, custom: true }),
    '4 hours')
})

test('the chips stop at what the server accepts', () => {
  assert.deepEqual(autoLockPresets(null), [])
  const all = autoLockPresets(view)
  assert.equal(all[0], 300)
  assert.equal(all[all.length - 1], 86400)
  assert.deepEqual(autoLockPresets({ ...view, max_seconds: 3600 }), [300, 900, 1800, 3600])
})

test('a typed length becomes seconds in the unit beside it', () => {
  assert.equal(autoLockFromInput('45', 'minutes'), 2700)
  assert.equal(autoLockFromInput(' 2 ', 'hours'), 7200)
  assert.equal(autoLockFromInput('1.5', 'hours'), 5400)
  assert.equal(autoLockFromInput('', 'minutes'), null)
  assert.equal(autoLockFromInput('soon', 'minutes'), null)
  assert.equal(autoLockFromInput('0', 'minutes'), null)
  assert.equal(autoLockFromInput('-5', 'minutes'), null)
})

test('a stored length goes back in the field in the unit that suits it', () => {
  assert.deepEqual(autoLockToInput(7200), { value: '2', unit: 'hours' })
  assert.deepEqual(autoLockToInput(2700), { value: '45', unit: 'minutes' })
  assert.deepEqual(autoLockToInput(86400), { value: '24', unit: 'hours' })
  assert.deepEqual(autoLockToInput(0), { value: '', unit: 'minutes' })
  const round = autoLockToInput(autoLockFromInput('90', 'minutes'))
  assert.equal(autoLockFromInput(round.value, round.unit), 5400)
})

test('a length outside a minute to a day is refused with the limit named', () => {
  assert.equal(autoLockProblem(1800, view), null)
  assert.equal(autoLockProblem(60, view), null)
  assert.equal(autoLockProblem(86400, view), null)
  assert.equal(autoLockProblem(null, view), 'Type a length of time.')
  assert.equal(autoLockProblem(30, view), 'The shortest is 1 minute.')
  assert.equal(autoLockProblem(86460, view), 'The longest is 1 day.')
})
