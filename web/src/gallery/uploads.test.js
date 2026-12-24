import { test } from 'node:test'
import assert from 'node:assert/strict'

/* batches is the only part of uploads.js that runs without a browser; import
   it without the modules that need one. */
const src = (await import('node:fs')).readFileSync(new URL('./uploads.js', import.meta.url), 'utf8')
const body = src.slice(src.indexOf('const BATCH_FILES'), src.indexOf('/* When a file was taken'))
const { batches } = await import('data:text/javascript,' + encodeURIComponent(body))

test('a camera roll goes up a few pictures at a time', () => {
  const files = Array.from({ length: 14 }, (_, i) => ({ name: `${i}.jpg`, size: 1000 }))
  assert.deepEqual(batches(files).map((b) => b.length), [6, 6, 2])
  assert.deepEqual(batches([]), [])
})

test('a batch stops before it is too heavy, and a huge file goes alone', () => {
  const mb = 1024 * 1024
  const sizes = [200 * mb, 100 * mb, 10 * mb, 900 * mb, 5 * mb]
  const got = batches(sizes.map((size, i) => ({ name: `${i}`, size }))).map((b) => b.map((f) => f.name).join(''))
  assert.deepEqual(got, ['0', '12', '3', '4'])
})
