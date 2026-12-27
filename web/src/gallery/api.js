/* SAND Gallery's calls to the vault it is served from. Thumbnails, pictures
   and the session are the vault's own endpoints; /api/gallery is the vault
   read as a photo library. */

import { zoneOffset } from './days.js'

export class ApiError extends Error {
  constructor(message, code, status) {
    super(message)
    this.code = code
    this.status = status
  }
}

async function request(path, { method = 'GET', body, formData, signal } = {}) {
  const init = { method, signal, credentials: 'same-origin', headers: {} }
  if (formData) {
    init.body = formData
  } else if (body !== undefined) {
    init.headers['Content-Type'] = 'application/json'
    init.body = JSON.stringify(body)
  }
  const resp = await fetch(path, init)
  const type = resp.headers.get('Content-Type') || ''
  if (!type.includes('application/json')) {
    if (!resp.ok) throw new ApiError(`${resp.status} ${resp.statusText}`, 'HTTP_ERROR', resp.status)
    return null
  }
  const payload = await resp.json()
  if (!resp.ok) throw new ApiError(payload.error || 'request failed', payload.code, resp.status)
  return payload
}

const tz = () => `tz=${zoneOffset()}`

export const api = {
  status: () => request('/api/vault'),
  unlock: (password) => request('/api/vault/unlock', { method: 'POST', body: { password } }),
  lock: () => request('/api/vault/lock', { method: 'POST' }),
  folders: () => request('/api/folders'),

  gallery: () => request('/api/gallery'),
  saveSettings: (settings) => request('/api/gallery/settings', { method: 'PUT', body: settings }),
  timeline: () => request(`/api/gallery/timeline?${tz()}`),
  month: (key, signal) => request(`/api/gallery/timeline/${key}?${tz()}`, { signal }),
  fileAlbums: (id) => request(`/api/gallery/files/${id}`),

  createAlbum: (name, items = []) => request('/api/gallery/albums', { method: 'POST', body: { name, items } }),
  updateAlbum: (id, change) => request(`/api/gallery/albums/${id}`, { method: 'PATCH', body: change }),
  deleteAlbum: (id) => request(`/api/gallery/albums/${id}`, { method: 'DELETE' }),
  albumItems: (id) => request(`/api/gallery/albums/${id}/items`),
  changeAlbum: (id, { add = [], remove = [] }) =>
    request(`/api/gallery/albums/${id}/items`, { method: 'POST', body: { add, remove } }),

  upload: (formData, signal) => request('/api/gallery/uploads', { method: 'POST', formData, signal }),
  // A delete is a run on the vault: started here, followed and stopped below.
  deletePictures: (ids) => request('/api/gallery/delete', { method: 'POST', body: { ids } }),
  deleteRuns: () => request('/api/delete/runs'),
  stopDelete: (run) => request(`/api/delete/runs/${run}`, { method: 'DELETE' }),
  // What the vault did, how it came out and how long it took, a page at a time.
  activity: (offset = 0, limit = 20) => request(`/api/activity?offset=${offset}&limit=${limit}`),
  clearActivity: () => request('/api/activity', { method: 'DELETE' }),
  setPreview: (id, blob) => fetch(`/api/gallery/files/${id}/preview`, { method: 'PUT', body: blob, credentials: 'same-origin' }),
  previewURL: (id) => `/api/gallery/files/${id}/preview`,
  setThumb: (id, blob) => fetch(`/api/files/${id}/thumb`, { method: 'PUT', body: blob, credentials: 'same-origin' }),

  thumbURL: (id) => `/api/files/${id}/thumb`,
  contentURL: (id) => `/api/files/${id}/content`,
}
