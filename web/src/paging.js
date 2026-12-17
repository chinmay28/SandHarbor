/* A large folder, a page at a time.

   A folder with a hundred thousand files in it used to arrive as one listing
   — every row, every part of every row — which a phone had to download and
   parse before it could draw the first screen, and often never did. Now the
   browser asks for the first page of the folder in the order it is shown,
   and for the next page only when somebody scrolls near the end of what is
   drawn. The server says how many files there are and what they come to, so
   the heading is right from the first page. See vault.ListPage.

   This module is the bookkeeping, kept apart from React so it can be tested:
   what to ask for, how a page joins the ones already here, and whether there
   is more to come. */

/* How many files one page carries: a few screens of rows on any device, and
   small enough to arrive and draw at once on a phone. */
export const PAGE_SIZE = 300

/* The most one request may carry — the server's MaxListPage. */
export const MAX_PAGE = 2000

/* The query a page is asked for with. `sort` and `dir` are the browser's
   view preferences (see view.js), which are what the server orders by. */
export function pageQuery({ offset = 0, limit = PAGE_SIZE, sort = 'name', dir = 'asc' } = {}) {
  const params = new URLSearchParams()
  if (offset > 0) params.set('offset', String(offset))
  params.set('limit', String(limit))
  params.set('sort', sort)
  params.set('order', dir === 'desc' ? 'desc' : 'asc')
  return params
}

/* Whether some of the folder's files have not been fetched yet. A listing
   asked for whole carries no `page` and is never partial. */
export function isPartial(listing) {
  if (!listing?.page) return false
  return (listing.files?.length || 0) < listing.page.total
}

/* Where the next page starts. */
export function nextOffset(listing) {
  return listing?.files?.length || 0
}

/* How many files to ask for when a folder already on screen is listed again
   — after an upload, a delete, a rename. As many as are drawn, so the rows
   somebody has scrolled through do not vanish from under them, within what
   one request may carry. */
export function reloadLimit(listing) {
  const loaded = listing?.files?.length || 0
  const pages = Math.max(1, Math.ceil(loaded / PAGE_SIZE))
  return Math.min(MAX_PAGE, pages * PAGE_SIZE)
}

/* Whether `page` is the one that follows `listing`: the same folder, cut in
   the same order, starting where it ends. Anything else is an answer to a
   question the browser has stopped asking and is dropped. */
export function follows(listing, page) {
  if (!listing?.page || !page?.page) return false
  return listing.path === page.path
    && listing.page.sort === page.page.sort
    && !!listing.page.desc === !!page.page.desc
    && page.page.offset === nextOffset(listing)
}

/* The listing with the next page of files joined onto the end of it.

   Everything said per file — which have a picture, which are films, which
   this machine cannot read alone, which are repositories — is said for the
   page's files only, so it is merged too. What is said about the folder
   (its subfolders, its settings) came with the first page and stays. The
   totals are the newest: the folder may have changed in between.

   A file already drawn is not drawn twice, which is what a file arriving
   between two pages would otherwise do to the second. */
export function mergePage(listing, page) {
  if (!follows(listing, page)) return listing
  const have = new Set(listing.files.map((f) => f.id))
  const fresh = (page.files || []).filter((f) => !have.has(f.id))
  return {
    ...listing,
    files: [...listing.files, ...fresh],
    thumbs: union(listing.thumbs, page.thumbs),
    tracked_repos: union(listing.tracked_repos, page.tracked_repos),
    movies: merged(listing.movies, page.movies),
    unreachable: merged(listing.unreachable, page.unreachable),
    page: { ...page.page, offset: listing.page.offset },
  }
}

function union(a, b) {
  if (!b?.length) return a
  return [...new Set([...(a || []), ...b])]
}

function merged(a, b) {
  if (!b || Object.keys(b).length === 0) return a
  return { ...(a || {}), ...b }
}

/* What the folder holds, for its heading: files, bytes, folders and the
   number of distinct clouds holding a part of any file. From the server's
   totals when the listing is paged — the rows on hand are only some of the
   folder — and counted off the rows when it is whole. */
export function folderTotals(listing) {
  if (!listing) return null
  const folders = listing.folders?.length || 0
  if (listing.page) {
    return { folders, files: listing.page.total, bytes: listing.page.bytes, clouds: listing.page.clouds }
  }
  const files = listing.files || []
  let bytes = 0
  const clouds = new Set()
  for (const file of files) {
    bytes += file.size || 0
    for (const shard of file.shards || []) {
      if (shard.provider_id) clouds.add(shard.provider_id)
    }
  }
  return { folders, files: files.length, bytes, clouds: clouds.size }
}
