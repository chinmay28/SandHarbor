/* Sending pictures to the vault. Each goes with the time it was taken and
   the thumbnail the page drew of it; the server files it under the upload
   root by year and month. */

import { makeThumbnail } from '../thumbs'
import { api } from './api'
import { exifDate } from './exif'
import { zoneOffset } from './days'
import { PREVIEW_EDGE, scaled } from './preview'

/* A request carries a few pictures, not a camera roll: small enough that one
   failing costs little, and that none meets the server's request ceiling. */
const BATCH_FILES = 6
const BATCH_BYTES = 256 * 1024 * 1024

export function batches(files) {
  const out = []
  let batch = []
  let bytes = 0
  for (const f of files) {
    if (batch.length && (batch.length >= BATCH_FILES || bytes + f.size > BATCH_BYTES)) {
      out.push(batch); batch = []; bytes = 0
    }
    batch.push(f)
    bytes += f.size
  }
  if (batch.length) out.push(batch)
  return out
}

/* When a file was taken: what its EXIF says, else the file's own time. */
export async function takenAt(file) {
  if (/\.jpe?g$/i.test(file.name) || file.type === 'image/jpeg') {
    try {
      const date = exifDate(await file.slice(0, 128 * 1024).arrayBuffer())
      if (date) return date.getTime()
    } catch { /* fall through */ }
  }
  return file.lastModified || Date.now()
}

/* Uploads files, reporting progress as { done, total, failed, current }.
   Resolves to the same once every batch has been tried. */
export async function uploadFiles(files, { largeThumbs = false, onProgress = () => {}, signal } = {}) {
  const state = { done: 0, total: files.length, failed: [], current: '' }
  for (const batch of batches(files)) {
    if (signal?.aborted) break
    const form = new FormData()
    state.current = batch[0].name
    onProgress({ ...state })
    for (let i = 0; i < batch.length; i++) {
      const file = batch[i]
      form.append('files[]', file, file.name)
      form.append(`mod-${i}`, String(await takenAt(file)))
      const thumb = await makeThumbnail(file, file.type, file.name)
      if (thumb) form.append(`thumb-${i}`, thumb, 'thumb.jpg')
    }
    form.append('tz', String(zoneOffset()))
    try {
      const resp = await api.upload(form, signal)
      const results = resp?.results || []
      for (let i = 0; i < batch.length; i++) {
        const result = results[i]
        if (!result?.ok) { state.failed.push({ name: batch[i].name, error: result?.error || 'not stored' }); continue }
        if (largeThumbs && result.file?.id && batch[i].type.startsWith('image/')) {
          const preview = await scaled(batch[i], PREVIEW_EDGE)
          if (preview) await api.setPreview(result.file.id, preview).catch(() => {})
        }
      }
    } catch (err) {
      for (const f of batch) state.failed.push({ name: f.name, error: err.message })
    }
    state.done += batch.length
    onProgress({ ...state })
  }
  state.current = ''
  onProgress({ ...state })
  return state
}
