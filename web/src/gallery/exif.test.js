import { test } from 'node:test'
import assert from 'node:assert/strict'
import { exifDate } from './exif.js'

/* A JPEG head with one EXIF segment: IFD0 pointing at an Exif sub-directory
   that holds DateTimeOriginal. */
function jpegWith(stamp, { little = true, tag = 0x9003, inSub = true } = {}) {
  const tiff = new DataView(new ArrayBuffer(8 + 2 + 12 + 4 + 2 + 12 + 4 + 20))
  const u16 = (at, v) => tiff.setUint16(at, v, little)
  const u32 = (at, v) => tiff.setUint32(at, v, little)
  tiff.setUint8(0, little ? 0x49 : 0x4d); tiff.setUint8(1, little ? 0x49 : 0x4d)
  u16(2, 42); u32(4, 8)
  const sub = 8 + 2 + 12 + 4
  const text = sub + 2 + 12 + 4
  u16(8, 1)
  if (inSub) { u16(10, 0x8769); u16(12, 4); u32(14, 1); u32(18, sub) }
  else { u16(10, tag); u16(12, 2); u32(14, 20); u32(18, text) }
  u16(sub, 1); u16(sub + 2, tag); u16(sub + 4, 2); u32(sub + 6, 20); u32(sub + 10, text)
  for (let i = 0; i < stamp.length; i++) tiff.setUint8(text + i, stamp.charCodeAt(i))

  const body = new Uint8Array(tiff.buffer)
  const out = new Uint8Array(2 + 4 + 6 + body.length + 2)
  out.set([0xff, 0xd8, 0xff, 0xe1, (body.length + 8) >> 8, (body.length + 8) & 0xff])
  out.set([0x45, 0x78, 0x69, 0x66, 0, 0], 6)
  out.set(body, 12)
  out.set([0xff, 0xd9], 12 + body.length)
  return out.buffer
}

test('reads the time a picture was taken, as the camera wrote it', () => {
  const want = new Date(2026, 11, 24, 8, 12, 33).getTime()
  assert.equal(exifDate(jpegWith('2026:12:24 08:12:33')).getTime(), want)
  assert.equal(exifDate(jpegWith('2026:12:24 08:12:33', { little: false })).getTime(), want)
  // No DateTimeOriginal: the plain DateTime in the main directory will do.
  assert.equal(exifDate(jpegWith('2026:12:24 08:12:33', { tag: 0x0132, inSub: false })).getTime(), want)
})

test('anything else is no date', () => {
  assert.equal(exifDate(new ArrayBuffer(0)), null)
  assert.equal(exifDate(new Uint8Array([0x89, 0x50, 0x4e, 0x47]).buffer), null)
  assert.equal(exifDate(new Uint8Array([0xff, 0xd8, 0xff, 0xd9]).buffer), null)
  assert.equal(exifDate(jpegWith('0000:00:00 00:00:00')), null)
  assert.equal(exifDate(jpegWith('not a date at all..')), null)
  // Cut short mid-segment.
  assert.equal(exifDate(jpegWith('2026:12:24 08:12:33').slice(0, 30)), null)
})
