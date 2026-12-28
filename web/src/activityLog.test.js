import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  accountLine, activityCount, activityTitle, activityTone, pageCount, pageOf, slowestAccount, tookText, whenText,
} from './activityLog.js'

test('a duration is said in the units that fit it', () => {
  assert.equal(tookText(0), '0 ms')
  assert.equal(tookText(40), '40 ms')
  assert.equal(tookText(450), '0.5 s')
  assert.equal(tookText(4200), '4.2 s')
  assert.equal(tookText(42000), '42 s')
  assert.equal(tookText(185000), '3 min 5 s')
  assert.equal(tookText(180000), '3 min')
  assert.equal(tookText(7800000), '2 h 10 min')
  assert.equal(tookText(undefined), '0 ms')
})

test('an entry is titled by what it did and how it ended', () => {
  assert.equal(activityTitle({ kind: 'delete', what: '/Photos/lake.jpg', outcome: 'done' }), 'Deleted /Photos/lake.jpg')
  assert.equal(activityTitle({ kind: 'delete', what: '46 items', outcome: 'stopped' }), 'Delete of 46 items stopped')
  assert.equal(activityTitle({ kind: 'delete', what: '46 items', outcome: 'failed' }), 'Delete of 46 items failed')
  assert.equal(activityTitle({ kind: 'later', what: 'x', outcome: 'done' }), 'Finished x')
  assert.equal(activityTitle({ kind: 'erase', what: '3 parts left with Drime', outcome: 'done' }),
    'Erased 3 parts left with Drime')
  assert.equal(activityTitle({ kind: 'erase', what: '3 parts left with Drime', outcome: 'failed' }),
    'Erasing 3 parts left with Drime failed')
})

test('the count says how far it got only when it stopped short', () => {
  assert.equal(activityCount({ files: 46, of: 46 }), '46 files')
  assert.equal(activityCount({ files: 1, of: 1 }), '1 file')
  assert.equal(activityCount({ files: 12, of: 46 }), '12 of 46 files')
  assert.equal(activityCount({ files: 300, of: 300, folders: 2 }), '300 files, 2 folders')
  // What a delete left a slow account to finish is counted in parts.
  assert.equal(activityCount({ kind: 'erase', files: 2, of: 3 }), '2 of 3 parts')
  assert.equal(activityCount({ kind: 'erase', files: 1, of: 1 }), '1 part')
})

test('the tone follows the outcome, and warnings dull a success', () => {
  assert.equal(activityTone({ outcome: 'done' }), 'success')
  assert.equal(activityTone({ outcome: 'done', notes: ['part left behind'] }), 'warn')
  assert.equal(activityTone({ outcome: 'done', notes_left_out: 3 }), 'warn')
  assert.equal(activityTone({ outcome: 'stopped' }), 'warn')
  assert.equal(activityTone({ outcome: 'failed' }), 'error')
})

test('an account is summed up by its parts, its average and its worst', () => {
  assert.equal(accountLine({ parts: 46, total_ms: 92000, slowest_ms: 61000 }), '46 parts · 2.0 s each · slowest 1 min 1 s')
  assert.equal(accountLine({ parts: 1, total_ms: 300, slowest_ms: 300 }), '1 part · 0.3 s each')
  assert.equal(accountLine({ parts: 4, total_ms: 400, slowest_ms: 200, failed: 2 }), '4 parts · 0.1 s each · slowest 0.2 s · 2 not erased')
})

test('the slowest account is named only when it cost real time', () => {
  const quick = { name: 'Disk', slowest_ms: 20 }
  const slow = { name: 'Box', slowest_ms: 61000 }
  assert.equal(slowestAccount({ accounts: [quick, slow] }).name, 'Box')
  assert.equal(slowestAccount({ accounts: [quick, { name: 'Other', slowest_ms: 30 }] }), null)
  assert.equal(slowestAccount({ accounts: [slow] }), null)
  assert.equal(slowestAccount({}), null)
})

test('pages are counted from one and there is always one', () => {
  assert.equal(pageCount(0), 1)
  assert.equal(pageCount(20), 1)
  assert.equal(pageCount(21), 2)
  assert.equal(pageCount(45, 10), 5)
  assert.equal(pageOf(0), 1)
  assert.equal(pageOf(40), 3)
  assert.equal(pageOf(10, 10), 2)
})

test('today is a time and any other day is a day and a time', () => {
  const now = new Date(2026, 11, 27, 15, 0)
  assert.doesNotMatch(whenText(new Date(2026, 11, 27, 9, 5).toISOString(), now), /Dec|27/)
  assert.match(whenText(new Date(2026, 11, 20, 9, 5).toISOString(), now), /20/)
  assert.equal(whenText('not a date', now), '')
})
