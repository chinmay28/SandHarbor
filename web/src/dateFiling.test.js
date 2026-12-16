import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  dateFilingChanged, dateFilingOutcomeText, dateFilingTone, describeDateFiling,
} from './dateFiling.js'

test('a run with no plan yet says it is reading, on a bar with no end', () => {
  for (const at of [null, undefined, {}, { files: 0, done: 0 }]) {
    const { label, fraction } = describeDateFiling(at, '3s')
    assert.match(label, /Reading/)
    assert.equal(fraction, null)
  }
})

test('a run going counts files and names the folder it is filing into', () => {
  const { label, fraction } = describeDateFiling(
    { files: 800, done: 200, filed: 200, current: '2019/July' }, '12s',
  )
  assert.equal(label, '200 of 800 files filed · 2019/July · 12s')
  assert.equal(fraction, 0.25)
})

test('what could not be filed shows while the run is still going', () => {
  const { label } = describeDateFiling({ files: 10, done: 5, filed: 4, unfiled: 1 })
  assert.equal(label, '5 of 10 files filed · 1 left where it was')
})

test('the bar never runs past its end', () => {
  assert.equal(describeDateFiling({ files: 3, done: 9 }).fraction, 1)
})

test('a clean run says what it filed and what it made', () => {
  const run = { result: { path: '/roll', files: 3, done: 3, filed: 3, folders: 2 } }
  assert.equal(dateFilingOutcomeText(run), '3 files in /roll filed by date, into 2 new folders.')
  assert.equal(dateFilingTone(run), 'success')
  assert.equal(dateFilingChanged(run), true)
})

test('one file into a folder already there is singular and makes nothing', () => {
  const run = { result: { path: '/roll', files: 1, done: 1, filed: 1, folders: 0 } }
  assert.equal(dateFilingOutcomeText(run), '1 file in /roll filed by date.')
})

test('the folders cleared up afterwards are counted', () => {
  const text = dateFilingOutcomeText({
    result: { path: '/roll', files: 4, done: 4, filed: 4, folders: 1, removed: 1 },
  })
  assert.match(text, /1 folder left holding nothing was removed\./)
})

test('a file that stayed is said, with the first reason, and is a warning', () => {
  const run = {
    result: {
      path: '/roll', files: 2, done: 2, filed: 1, unfiled: 1, folders: 1,
      notes: ['/roll/a.jpg: /roll/2026/January/a.jpg already exists'],
    },
  }
  const text = dateFilingOutcomeText(run)
  assert.match(text, /^1 file in \/roll filed by date/)
  assert.match(text, /1 could not be filed and is where it was — \/roll\/a\.jpg: .* already exists\./)
  assert.equal(dateFilingTone(run), 'warn')
})

test('a stopped run says how much is left and that asking again finishes it', () => {
  const run = { result: { path: '/roll', files: 900, done: 500, filed: 500, folders: 4, stopped: true } }
  const text = dateFilingOutcomeText(run)
  assert.match(text, /Stopped with 400 files still to file — filing again picks up exactly what is left\./)
  assert.equal(dateFilingTone(run), 'info')
  assert.equal(dateFilingChanged(run), true)
})

test('a run stopped before it filed anything changed nothing', () => {
  const run = { result: { path: '/roll', files: 900, done: 0, filed: 0, folders: 0, stopped: true } }
  assert.equal(dateFilingChanged(run), false)
})

test('a run with nothing to do says so and changed nothing', () => {
  const run = { result: { path: '/roll', files: 0, done: 0, filed: 0 } }
  assert.match(dateFilingOutcomeText(run), /Nothing in \/roll needed filing/)
  assert.equal(dateFilingChanged(run), false)
  assert.equal(dateFilingTone(run), 'success')
})

test('a run that failed says why, keeps what it did, and refreshes the page', () => {
  const run = { error: 'stopped after 500 of 900 files: vault is locked' }
  const text = dateFilingOutcomeText(run)
  assert.match(text, /did not finish: stopped after 500 of 900 files: vault is locked\./)
  assert.match(text, /filing again picks up exactly what is left/)
  assert.equal(dateFilingTone(run), 'error')
  assert.equal(dateFilingChanged(run), true)
})
