import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  dateFilingOutcomeText, describeOrganizeRun, describePrune, flattenOutcomeText, organizeRunChanged,
  organizeRunTone, pruneOutcomeText, describeTimeFix, timeFixOutcomeText, timeFixTone, timeFixChanged,
} from './organizeRuns.js'

test('a run with no plan yet says it is reading, on a bar with no end', () => {
  for (const at of [null, undefined, {}, { files: 0, done: 0 }]) {
    const { label, fraction } = describeOrganizeRun(at, '3s')
    assert.match(label, /Reading/)
    assert.equal(fraction, null)
  }
})

test('a run with nothing to move says what it is doing instead', () => {
  const { label } = describeOrganizeRun({ files: 0, current: 'clearing up the folders left empty' })
  assert.equal(label, 'Clearing up the folders left empty…')
})

test('a run going counts files and names the folder it is moving into', () => {
  const { label, fraction } = describeOrganizeRun(
    { files: 800, done: 200, moved: 200, current: '2019/July' }, '12s', 'filed',
  )
  assert.equal(label, '200 of 800 files filed · 2019/July · 12s')
  assert.equal(fraction, 0.25)
})

test('what could not be moved shows while the run is still going', () => {
  const { label } = describeOrganizeRun({ files: 10, done: 5, moved: 4, unmoved: 1 })
  assert.equal(label, '5 of 10 files moved · 1 left where it was')
})

test('the bar never runs past its end', () => {
  assert.equal(describeOrganizeRun({ files: 3, done: 9 }).fraction, 1)
})

test('a clean filing says what it filed and what it made', () => {
  const run = { result: { path: '/roll', files: 3, done: 3, moved: 3, folders: 2 } }
  assert.equal(dateFilingOutcomeText(run), '3 files in /roll filed by date, into 2 new folders.')
  assert.equal(organizeRunTone(run), 'success')
  assert.equal(organizeRunChanged(run), true)
})

test('one file into a folder already there is singular and makes nothing', () => {
  const run = { result: { path: '/roll', files: 1, done: 1, moved: 1, folders: 0 } }
  assert.equal(dateFilingOutcomeText(run), '1 file in /roll filed by date.')
})

test('the folders cleared up afterwards are counted', () => {
  const text = dateFilingOutcomeText({
    result: { path: '/roll', files: 4, done: 4, moved: 4, folders: 1, removed: 1 },
  })
  assert.match(text, /1 folder left holding nothing was removed\./)
})

test('a file that stayed is said, with the first reason, and is a warning', () => {
  const run = {
    result: {
      path: '/roll', files: 2, done: 2, moved: 1, unmoved: 1, folders: 1,
      notes: ['/roll/a.jpg: /roll/2026/January/a.jpg already exists'],
    },
  }
  const text = dateFilingOutcomeText(run)
  assert.match(text, /^1 file in \/roll filed by date/)
  assert.match(text, /1 could not be moved and is where it was — \/roll\/a\.jpg: .* already exists\./)
  assert.equal(organizeRunTone(run), 'warn')
})

test('a stopped filing says how much is left and that asking again finishes it', () => {
  const run = { result: { path: '/roll', files: 900, done: 500, moved: 500, folders: 4, stopped: true } }
  const text = dateFilingOutcomeText(run)
  assert.match(text, /Stopped with 400 files still to file — filing again picks up exactly what is left\./)
  assert.equal(organizeRunTone(run), 'info')
  assert.equal(organizeRunChanged(run), true)
})

test('a run stopped before it moved anything changed nothing', () => {
  const run = { result: { path: '/roll', files: 900, done: 0, moved: 0, folders: 0, stopped: true } }
  assert.equal(organizeRunChanged(run), false)
})

test('a filing with nothing to do says so and changed nothing', () => {
  const run = { result: { path: '/roll', files: 0, done: 0, moved: 0 } }
  assert.equal(dateFilingOutcomeText(run), 'Nothing in /roll needed filing.')
  assert.equal(organizeRunChanged(run), false)
  assert.equal(organizeRunTone(run), 'success')
})

test('a run that failed says why, keeps what it did, and refreshes the page', () => {
  const run = { error: 'stopped after 500 of 900 files: vault is locked' }
  const text = dateFilingOutcomeText(run)
  assert.match(text, /did not finish: stopped after 500 of 900 files: vault is locked\./)
  assert.match(text, /filing again picks up exactly what is left/)
  assert.equal(organizeRunTone(run), 'error')
  assert.equal(organizeRunChanged(run), true)
})

test('a flatten says what it brought up and what it cleared', () => {
  const run = { result: { path: '/Photos/Timeline', files: 108449, done: 108449, moved: 108449, removed: 95 } }
  assert.equal(flattenOutcomeText(run),
    '108,449 files in /Photos/Timeline brought up. 95 folders left holding nothing were removed.')
})

test('a flatten keeping a level counts the folders it made', () => {
  const run = { result: { path: '/films', files: 3, done: 3, moved: 3, folders: 2 } }
  assert.equal(flattenOutcomeText(run), '3 files in /films brought up, into 2 new folders.')
})

test('a flatten with nothing to move but folders to clear says only that', () => {
  const run = { result: { path: '/films', files: 0, done: 0, moved: 0, removed: 3 } }
  assert.equal(flattenOutcomeText(run), '3 folders left holding nothing were removed.')
  assert.equal(organizeRunChanged(run), true)
})

test('a flatten with nothing at all to do says so', () => {
  assert.equal(flattenOutcomeText({ result: { path: '/films', files: 0 } }), 'Nothing in /films needed flattening.')
})

test('a stopped flatten says to flatten again', () => {
  const text = flattenOutcomeText({ result: { path: '/f', files: 10, done: 4, moved: 4, stopped: true } })
  assert.match(text, /Stopped with 6 files still to move — flattening again picks up exactly what is left\./)
})

test('removing empty folders says how many went', () => {
  const run = { result: { path: '/phone', files: 0, removed: 5, kept: 0 } }
  assert.equal(pruneOutcomeText(run), '5 empty folders under /phone removed.')
  assert.equal(organizeRunTone(run), 'success')
  assert.equal(organizeRunChanged(run), true)
})

test('a folder that filled up since the dialog is named, not emptied', () => {
  const run = { result: { path: '/phone', removed: 1, kept: 1, notes: ['/phone/kept is not empty'] } }
  assert.equal(pruneOutcomeText(run),
    '1 empty folder under /phone removed. 1 folder had something in it by then and was left — /phone/kept is not empty.')
  assert.equal(organizeRunTone(run), 'warn')
})

test('removing empty folders with none left to remove says so and changes nothing', () => {
  const run = { result: { path: '/phone', removed: 0, kept: 0 } }
  assert.equal(pruneOutcomeText(run), 'No folder under /phone was empty any more.')
  assert.equal(organizeRunChanged(run), false)
})

test('a prune stopped before its write removed nothing', () => {
  const run = { result: { path: '/phone', removed: 0, kept: 0, stopped: true } }
  assert.equal(pruneOutcomeText(run), 'Stopped before any folder under /phone was removed.')
  assert.equal(organizeRunTone(run), 'info')
})

test('a prune that failed says nothing was removed', () => {
  assert.equal(pruneOutcomeText({ error: 'the vault is locked' }),
    'Removing the empty folders did not finish: the vault is locked. None of them was removed.')
})

test('the prune bar has no end to fill', () => {
  assert.deepEqual(describePrune('2s'), { label: 'Removing the empty folders…', detail: '2s', fraction: null })
})

test('a time fix going counts the files checked and names the folder being read', () => {
  const { label, fraction } = describeTimeFix({ files: 40, done: 10, fixed: 6, current: '2019' }, '1m')
  assert.equal(label, '10 of 40 files checked · 2019 · 1m')
  assert.equal(fraction, 0.25)
  assert.equal(describeTimeFix({ files: 0, current: 'setting the dates the names state' }).label,
    'Setting the dates the names state…')
})

test('a finished time fix says what it fixed and what it left', () => {
  const run = { result: { path: '/roll', files: 5, done: 5, fixed: 3, settled: 1, undated: 1 } }
  assert.equal(timeFixOutcomeText(run),
    '3 timestamps in /roll fixed. 1 already agreed with its date. 1 carries no date inside and was left alone.')
  assert.equal(timeFixTone(run), 'success')
  assert.equal(timeFixChanged(run), true)
})

test('a time fix that changed nothing says so and leaves the listing alone', () => {
  const run = { result: { path: '/roll', files: 2, done: 2, fixed: 0, settled: 2 } }
  assert.equal(timeFixOutcomeText(run), 'No timestamp in /roll needed changing. 2 already agreed with their date.')
  assert.equal(timeFixChanged(run), false)
})

test('a time fix names what it could not read, and a stopped one what is left', () => {
  const failed = { result: { path: '/r', files: 3, done: 3, fixed: 2, failed: 1, notes: ['/r/a.mp4: gone'] } }
  assert.equal(timeFixOutcomeText(failed), '2 timestamps in /r fixed. 1 could not be read — /r/a.mp4: gone.')
  assert.equal(timeFixTone(failed), 'warn')

  const stopped = { result: { path: '/r', files: 10, done: 4, fixed: 4, stopped: true } }
  assert.equal(timeFixOutcomeText(stopped),
    '4 timestamps in /r fixed. Stopped with 6 files still to check — fixing again picks up exactly what is left.')
  assert.equal(timeFixTone(stopped), 'info')
})
