/* The album list is one document in the vault, and SAND Gallery is not the
   only thing that writes it: another device does, and so does an Immich app
   pointed at the same vault. So the page reads it again now and then — see
   App's reloadAlbums — and this says whether what came back is news. */

/* What of an album shows on the page. */
const shown = (a) => [a.id, a.name, a.count, a.cover || '', a.updated || '']

/* sameAlbums reports whether two answers of GET /api/gallery list the same
   albums, in the same order, looking the same. A missing answer is the same
   only as another missing one. */
export function sameAlbums(before, after) {
  if (!before || !after) return before === after
  const a = before.albums || []
  const b = after.albums || []
  if (a.length !== b.length) return false
  return a.every((album, i) => shown(album).join('\n') === shown(b[i]).join('\n'))
}
