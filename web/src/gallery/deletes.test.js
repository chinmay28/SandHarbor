import { test } from 'node:test'
import assert from 'node:assert/strict'
import { followRun, fraction, outcomeText, progressText } from './deletes.js'

const run = (over) => ({ id: 'r1', at: { done: 0, total: 4 }, ...over })
const noWait = () => Promise.resolve()

test('a run says how far it is', () => {
  assert.equal(fraction(run({ at: { done: 1, total: 4 } })), 0.25)
  assert.equal(fraction(run({ at: { done: 9, total: 4 } })), 1)
  assert.equal(fraction({}), 0)
  assert.equal(progressText(run({ at: { done: 1, total: 4 } })), 'Deleting 4 pictures · 1 done')
  assert.equal(progressText(run({ waiting: true, at: { done: 0, total: 1 } })), 'Waiting to delete 1 picture')
  assert.equal(progressText(run(), true), 'Stopping…')
})

test('a finished run says what it came to', () => {
  assert.equal(outcomeText(run({ done: true, report: { deleted: 4, warnings: [] } })), '4 pictures deleted')
  assert.equal(outcomeText(run({ done: true, report: { deleted: 1, warnings: ['x'] }, at: { done: 1, total: 1 } })),
    '1 picture deleted, 1 part left behind on a cloud')
  assert.equal(outcomeText(run({ done: true, cancelled: true, report: { deleted: 2 } })),
    'Stopped: 2 of 4 deleted, the rest are still here')
  assert.equal(outcomeText(run({ done: true, error: 'vault is locked', report: { deleted: 1 } })),
    '1 of 4 deleted, then it failed: vault is locked')
  assert.match(outcomeText(null), /interrupted/)
})

test('a run is followed to its end, reporting as it goes', async () => {
  const answers = [
    { runs: [run({ waiting: true })] },
    { runs: [{ id: 'other', done: true }, run({ at: { done: 2, total: 4 } })] },
    { runs: [run({ done: true, at: { done: 4, total: 4 }, report: { deleted: 4 } })] },
  ]
  const seen = []
  const final = await followRun('r1', { list: async () => answers.shift(), onProgress: (r) => seen.push(r.at.done), wait: noWait })
  assert.equal(final.report.deleted, 4)
  assert.deepEqual(seen, [0, 2, 4])
})

test('a poll that fails is asked again, and a run the vault forgot is null', async () => {
  let calls = 0
  const list = async () => {
    calls++
    if (calls === 1) throw new Error('offline')
    return { runs: [] }
  }
  assert.equal(await followRun('r1', { list, wait: noWait }), null)
  assert.equal(calls, 2)
})

test('following stops when told to, and gives up on a vault that never answers', async () => {
  const locked = Object.assign(new Error('locked'), { status: 401 })
  let calls = 0
  const list = async () => { calls++; throw locked }
  assert.equal(await followRun('r1', { list, halt: (err) => err.status === 401, wait: noWait }), undefined)
  assert.equal(calls, 1)
  calls = 0
  assert.equal(await followRun('r1', { list, wait: noWait }), undefined)
  assert.equal(calls, 8)
})

test('a delete asked for and not yet answered says it is starting', async () => {
  const { startingRun } = await import('./deletes.js')
  assert.equal(progressText(startingRun(46)), 'Starting to delete 46 pictures…')
  assert.equal(progressText(startingRun(1)), 'Starting to delete 1 picture…')
  assert.equal(fraction(startingRun(46)), 0)
})
