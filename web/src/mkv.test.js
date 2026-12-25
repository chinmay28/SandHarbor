import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  describeMkv, folderMkvCount, folderMkvDeepChoice, folderMkvRow,
  mkvNameFor, mkvOutcomeText, mkvQueuePlace, mkvRecentLine, mkvWaitingText,
} from './mkv.js'
import { fileIcon, isPlayable, isTransportStream, previewKind } from './theme.js'

const MB = 1024 * 1024

test('a transport stream is one by its stored type, whatever it is called', () => {
  assert.equal(isTransportStream('video/mp2t', 'Film (2019).ts', 0), true)
  assert.equal(isTransportStream('video/MP2T; charset=binary', 'recording.bin', 0), true)
})

test('a stream stored as text before the server looked is told by its name and size', () => {
  // What a Debian machine's table calls ".ts", and what one with no table does.
  for (const mime of ['text/vnd.trolltech.linguist; charset=utf-8', 'application/octet-stream', '']) {
    assert.equal(isTransportStream(mime, 'Film (2019).ts', 4000 * MB), true, mime)
    assert.equal(isTransportStream(mime, 'clip.M2TS', 2 * MB), true, mime)
  }
})

test('a source file is not a stream, and nothing is one on its name alone', () => {
  assert.equal(isTransportStream('text/vnd.trolltech.linguist; charset=utf-8', 'main.ts', 4096), false)
  assert.equal(isTransportStream('text/plain; charset=utf-8', 'main.ts', 0), false)
  assert.equal(isTransportStream('', 'Film (2019).ts'), false)
  assert.equal(isTransportStream('video/x-matroska', 'Film.mkv', 4000 * MB), false)
  assert.equal(isTransportStream('application/octet-stream', 'notes.txt', 4000 * MB), false)
})

test('a stream gets no preview in the page, least of all the text one', () => {
  assert.equal(previewKind('video/mp2t', 'Film.ts', 4000 * MB), null)
  assert.equal(previewKind('text/vnd.trolltech.linguist; charset=utf-8', 'Film.ts', 4000 * MB), null)
  // A source file still opens as text, by its type or by its name.
  assert.equal(previewKind('text/vnd.trolltech.linguist; charset=utf-8', 'main.ts', 4096), 'text')
  assert.equal(previewKind('application/octet-stream', 'main.ts', 4096), 'text')
  // And everything else is as it was, with a size or without.
  assert.equal(previewKind('video/x-matroska', 'Film.mkv', 4000 * MB), 'video')
  assert.equal(previewKind('image/png', 'photo.png'), 'image')
})

test('a stream is drawn as a film and offered to a player', () => {
  assert.equal(fileIcon('video/mp2t', 'Film.ts', 4000 * MB), '🎬')
  assert.equal(fileIcon('text/vnd.trolltech.linguist', 'Film.ts', 4000 * MB), '🎬')
  assert.equal(fileIcon('text/vnd.trolltech.linguist', 'main.ts', 4096), '📄')
  assert.equal(isPlayable('text/vnd.trolltech.linguist', 'Film.ts'), true)
})

test('the MKV is named after the file it is made from', () => {
  assert.equal(mkvNameFor('Film.iso'), 'Film.mkv')
  assert.equal(mkvNameFor('A Film (2019).ts'), 'A Film (2019).mkv')
  assert.equal(mkvNameFor('Some.Film.2160p.ISO'), 'Some.Film.2160p.mkv')
  assert.equal(mkvNameFor('recording'), 'recording.mkv')
})

test('a run says what it is reading, and how far it has got', () => {
  assert.equal(describeMkv(null, '3s').label, 'Starting…')
  assert.match(describeMkv({ file: '/films/Film.iso', stage: 'reading' }).label, /disc image/)
  const at = describeMkv({ file: '/films/Film.ts', name: 'Film.mkv', stage: 'reading', done: 512 * MB, total: 1024 * MB }, '12s')
  assert.match(at.label, /out of the stream/)
  assert.equal(at.fraction, 0.5)
  assert.equal(at.detail, '512 MB of 1 GB · 12s')
  assert.equal(describeMkv({ file: '/Film.ts', name: 'Film.mkv', stage: 'storing' }).label, 'Storing Film.mkv…')
})

const made = { name: 'Film.mkv', dir: '/films', size: 1024 * MB, video: 1, audio: 2, subtitles: 0 }

test('a finished run says where the MKV is and what became of what it was made from', () => {
  assert.equal(
    mkvOutcomeText({ result: made }),
    'Film.mkv is in /films, beside the disc image it was made from: 1 GB, with 1 video, 2 audio and 0 subtitle tracks.',
  )
  assert.equal(
    mkvOutcomeText({ result: { ...made, dir: '/', stream: true, replaced: true } }),
    'Film.mkv has taken the place of the stream it was made from, in the top folder: 1 GB, with 1 video, 2 audio and 0 subtitle tracks.',
  )
  assert.match(
    mkvOutcomeText({ result: { ...made, stream: true, kept: 'The stream has a track an MKV cannot hold, so it was kept beside the MKV.' } }),
    /Film\.mkv is in \/films: .* tracks\. The stream has a track an MKV cannot hold/,
  )
})

test('a run that did not finish says why, and a stopped one is not a failure', () => {
  assert.equal(mkvOutcomeText({ error: 'the conversion was stopped' }), 'Converting to MKV was stopped. Nothing was kept.')
  assert.equal(mkvOutcomeText({}), 'Converting to MKV was stopped. Nothing was kept.')
  assert.match(mkvOutcomeText({ error: 'the MKV runs 5s where the stream runs 1m0s' }), /did not finish: the MKV runs 5s/)
})

test('the queue says where a file is in it', () => {
  const status = { queue: [{ id: 'b', file: '/Two.ts' }, { id: 'c', file: '/Three.ts' }] }
  assert.equal(mkvQueuePlace(status, 'b'), 1)
  assert.equal(mkvQueuePlace(status, 'c'), 2)
  assert.equal(mkvQueuePlace(status, 'a'), 0)
  assert.equal(mkvQueuePlace(null, 'a'), 0)
  assert.equal(mkvWaitingText(status), '2 more waiting')
  assert.equal(mkvWaitingText({ queue: [] }), '')
  assert.equal(mkvWaitingText(undefined), '')
})

test('each of the last conversions is one line', () => {
  assert.deepEqual(
    mkvRecentLine({ file: '/films/Film.ts', name: 'Film.mkv', replaced: true, auto: true }),
    { tone: 'success', text: 'Film.ts (on arrival): now Film.mkv.' },
  )
  assert.deepEqual(
    mkvRecentLine({ file: '/Film.iso', name: 'Film.mkv' }),
    { tone: 'success', text: 'Film.iso: Film.mkv made beside it.' },
  )
  assert.equal(mkvRecentLine({ file: '/News.ts', name: 'News.mkv', kept: 'Kept, because.' }).tone, 'warn')
  assert.deepEqual(
    mkvRecentLine({ file: '/Film.ts', error: 'Film.mkv is already in this folder.' }),
    { tone: 'error', text: 'Film.ts: Film.mkv is already in this folder.' },
  )
  assert.equal(mkvRecentLine({ file: '/Film.ts', error: 'the conversion was stopped' }).tone, 'info')
})

const folderPlan = (here, all, extra = {}) => ({
  available: true,
  here: { streams: here, bytes: here * MB, taken: 0 },
  all: { streams: all, bytes: all * MB, taken: 0 },
  ...extra,
})

test('converting a folder is offered only where there is a stream to convert', () => {
  // Not until the server has answered, and not on a failure to ask.
  assert.equal(folderMkvRow(null).disabled, true)
  assert.equal(folderMkvRow(undefined).disabled, true)
  // Nothing here or below.
  const none = folderMkvRow(folderPlan(0, 0))
  assert.equal(none.disabled, true)
  assert.match(none.hint, /No transport streams/)
  // Streams, and every one already has its MKV.
  const done = folderMkvRow({ available: true, here: { streams: 0, taken: 2 }, all: { streams: 0, taken: 2 } })
  assert.equal(done.disabled, true)
  assert.match(done.hint, /already has its MKV/)
  // No ffmpeg on the server's machine, whatever the folder holds.
  const off = folderMkvRow(folderPlan(3, 3, { available: false, reason: 'ffmpeg is not installed.' }))
  assert.equal(off.disabled, true)
  assert.equal(off.hint, 'ffmpeg is not installed.')
})

test('the row says how many streams there are, and where', () => {
  assert.equal(folderMkvRow(folderPlan(1, 1)).disabled, false)
  assert.match(folderMkvRow(folderPlan(1, 1)).hint, /^1 transport stream in this folder/)
  assert.match(folderMkvRow(folderPlan(0, 4)).hint, /^4 transport streams in the folders below/)
  assert.match(folderMkvRow(folderPlan(2, 5)).hint, /^5 transport streams here and below, 2 of them in this folder/)
})

test('the folders below are a choice only when both have streams', () => {
  assert.deepEqual(folderMkvDeepChoice(folderPlan(2, 2)), { offered: false, forced: false })
  assert.deepEqual(folderMkvDeepChoice(folderPlan(2, 5)), { offered: true, forced: false })
  assert.deepEqual(folderMkvDeepChoice(folderPlan(0, 5)), { offered: false, forced: true })
  assert.deepEqual(folderMkvDeepChoice(null), { offered: false, forced: false })
  assert.equal(folderMkvCount(folderPlan(2, 5), false).streams, 2)
  assert.equal(folderMkvCount(folderPlan(2, 5), true).streams, 5)
  assert.equal(folderMkvCount(null, true).streams, 0)
})
