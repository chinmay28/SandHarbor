/* When a JPEG says it was taken. A file's own modified time is the day it was
   copied as often as the day it was shot; the camera wrote the real one in
   EXIF, and this reads it: DateTimeOriginal, else DateTime, as local time —
   which is what the camera's clock was.

   Returns a Date, or null for anything that is not a JPEG with a readable
   date. Only the head of the file is needed: pass its first 128 KB. */
export function exifDate(buffer) {
  const view = new DataView(buffer)
  if (view.byteLength < 4 || view.getUint16(0) !== 0xffd8) return null
  let at = 2
  while (at + 4 <= view.byteLength) {
    if (view.getUint8(at) !== 0xff) return null
    const marker = view.getUint8(at + 1)
    if (marker === 0xda || marker === 0xd9) return null
    const size = view.getUint16(at + 2)
    if (size < 2 || at + 2 + size > view.byteLength) return null
    if (marker === 0xe1 && size >= 8 && ascii(view, at + 4, 6) === 'Exif\0\0') {
      return tiffDate(new DataView(buffer, view.byteOffset + at + 10, size - 8))
    }
    at += 2 + size
  }
  return null
}

function ascii(view, at, length) {
  let out = ''
  for (let i = 0; i < length && at + i < view.byteLength; i++) out += String.fromCharCode(view.getUint8(at + i))
  return out
}

function tiffDate(tiff) {
  if (tiff.byteLength < 8) return null
  const order = ascii(tiff, 0, 2)
  if (order !== 'II' && order !== 'MM') return null
  const little = order === 'II'

  /* One directory's entries, as tag -> where its value is. */
  const read = (offset) => {
    const tags = new Map()
    if (offset < 8 || offset + 2 > tiff.byteLength) return tags
    const count = tiff.getUint16(offset, little)
    for (let i = 0; i < count; i++) {
      const entry = offset + 2 + i * 12
      if (entry + 12 > tiff.byteLength) break
      tags.set(tiff.getUint16(entry, little), {
        count: tiff.getUint32(entry + 4, little),
        value: tiff.getUint32(entry + 8, little),
      })
    }
    return tags
  }
  const text = (tag) => {
    if (!tag || tag.count < 19 || tag.value + 19 > tiff.byteLength) return null
    return parse(ascii(tiff, tag.value, 19))
  }

  const main = read(tiff.getUint32(4, little))
  const sub = main.has(0x8769) ? read(main.get(0x8769).value) : new Map()
  return text(sub.get(0x9003)) || text(sub.get(0x9004)) || text(main.get(0x0132))
}

/* "2026:12:24 08:12:33" */
function parse(s) {
  const m = /^(\d{4}):(\d{2}):(\d{2}) (\d{2}):(\d{2}):(\d{2})$/.exec(s)
  if (!m) return null
  const [y, mo, d, h, mi, sec] = m.slice(1).map(Number)
  if (y < 1970 || mo < 1 || mo > 12 || d < 1 || d > 31) return null
  const date = new Date(y, mo - 1, d, h, mi, sec)
  return Number.isNaN(date.getTime()) ? null : date
}
