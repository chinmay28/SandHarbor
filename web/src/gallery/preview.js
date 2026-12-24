/* Pictures the gallery draws for itself: the vault's 256px thumbnail for a
   file that has none yet, and the larger preview the gallery can keep beside
   it. Both are made in the page, where HEIC can be decoded and a photo's
   orientation is honoured, and both leave as a small JPEG. */

import { drawable } from '../heic'
import { makeThumbnail, MAX_SOURCE_BYTES } from '../thumbs'
import { api } from './api'

/* The longest edge of a preview: sharp on a phone held either way and on
   most of a desktop window, at about a twentieth of the original's bytes. */
export const PREVIEW_EDGE = 1600

/* A picture scaled to fit edge, as a JPEG blob; null when it cannot be drawn. */
export async function scaled(blob, edge, quality = 0.82) {
  try {
    const source = await drawable(blob)
    let bitmap
    try {
      bitmap = await createImageBitmap(source, { imageOrientation: 'from-image' })
    } catch {
      bitmap = await createImageBitmap(source)
    }
    try {
      const scale = Math.min(1, edge / Math.max(bitmap.width, bitmap.height))
      const canvas = document.createElement('canvas')
      canvas.width = Math.max(1, Math.round(bitmap.width * scale))
      canvas.height = Math.max(1, Math.round(bitmap.height * scale))
      const ctx = canvas.getContext('2d')
      ctx.imageSmoothingQuality = 'high'
      ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height)
      return await new Promise((resolve) => canvas.toBlob(resolve, 'image/jpeg', quality))
    } finally {
      bitmap.close?.()
    }
  } catch {
    return null
  }
}

/* Thumbnails for pictures stored without one, made a couple at a time as
   their tiles come into view and stored in the vault — where SAND Vault's own
   file list then shows them too. Each resolves to an object URL, or null. */
const waiting = []
const made = new Map()
let running = 0

export function ensureThumb(item) {
  if (item.video || item.size > MAX_SOURCE_BYTES) return Promise.resolve(null)
  if (!made.has(item.id)) {
    made.set(item.id, new Promise((resolve) => { waiting.push({ item, resolve }); pump() }))
  }
  return made.get(item.id)
}

function pump() {
  while (running < 2 && waiting.length) {
    const { item, resolve } = waiting.shift()
    running++
    draw(item).then(resolve, () => resolve(null)).finally(() => { running--; pump() })
  }
}

async function draw(item) {
  const resp = await fetch(api.contentURL(item.id), { credentials: 'same-origin' })
  if (!resp.ok) return null
  const thumb = await makeThumbnail(await resp.blob(), '', item.name)
  if (!thumb) return null
  api.setThumb(item.id, thumb).catch(() => {})
  return URL.createObjectURL(thumb)
}
