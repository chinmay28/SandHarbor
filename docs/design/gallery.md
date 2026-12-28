# SAND Gallery design

The user-facing tour is [the guide](../guide/gallery.md). This page is how it
is put together and why.

## Shape

```
 browser / Android WebView                    sand serve
 ─────────────────────────                    ──────────────────────────────
 web/src/gallery  (React)   ── /api/gallery ─▶ internal/server/handlers_gallery.go
   served at /gallery/                           │  session, scope, I/O
                                                 ▼
 apps/gallery  (Kotlin)                        internal/gallery   (pure)
   :core  backup logic, VaultClient              timeline · albums · upload paths
   :app   WebView, MediaStore, WorkManager       │
                                                 ▼
                                               internal/vault     (unchanged)
```

Gallery adds nothing to the vault's core. `internal/gallery` is a package with
no I/O at all: it turns a list of files into a timeline, edits the library
document, and says where an upload goes. The handlers do the reading and
writing through the same `vault.Vault` methods everything else uses. The PWA is
a second entry in the web build, sharing the theme, the thumbnail maker and the
HEIC decoder with SAND Vault's page.

## The library document

Settings and albums are one JSON document, stored as an ordinary vault file at
`<home>/.sand-gallery/gallery.json`:

```json
{
  "version": 1,
  "settings": { "folders": ["/Photos"], "upload_root": "/Photos", "large_thumbs": false },
  "albums": [
    { "id": "…", "name": "Tahoe 2026", "created": "…", "updated": "…", "cover": "<file id>",
      "items": [ { "id": "<file id>", "path": "/Photos/2026/December/IMG_1.jpg", "added": "…" } ] }
  ]
}
```

- **`upload_root` is the one setting SAND Vault also writes.** `PUT
  /api/gallery/root {"root": "/Photos/Timeline"}` sets the library up at that
  folder if there is none, and otherwise moves the upload root and adds the
  folder to `folders` unless one already shown covers it
  (`gallery.Library.SetRoot`). `GET /api/gallery` answers `root` whether or not
  a library exists — `/Photos`, where an Immich client's first upload would
  make one, when it does not. Uploads from both apps are filed at
  `<root>/<year>/<month name>` by `gallery.UploadDir`, the name
  `vault.DateSort` gives a month.
- **It lives in the vault** so that it is replicated, encrypted and recoverable
  with everything else, and so every device sees the same albums with no
  second store to keep in step.
- **It is found, not configured.** The server holds no "gallery home" setting;
  it looks through the index for `.sand-gallery/gallery.json` and takes the one
  nearest the root. A vault restored from a recovery kit has its gallery back
  with no further step.
- **A reference is an ID and a path.** The ID survives a rename or a move; the
  path survives a file being replaced (deleted and uploaded again). Resolution
  tries the ID, then the path, and silently drops what neither finds — an
  album never shows a broken tile.
- Writes are serialized per vault scope by a mutex in the server and go through
  `Upload` with overwrite. Two devices editing at the same instant is
  last-writer-wins on the whole document; with one owner that has not been
  worth a merge.

Everything under `.sand-gallery/` is left off the timeline.

## Timeline

`GET /api/gallery/timeline` returns only the months and how many items each
holds; `GET /api/gallery/timeline/{YYYY-MM}` returns one month's items. The
page lays out every month at its final height from the counts alone and fetches
a month when it scrolls into view, so a library of a hundred thousand pictures
opens as fast as one of a hundred and the scrollbar is honest from the start.

A file's date is the entry's `ModifiedAt`, which an upload sets from the file's
own date. Months are cut in the viewer's time zone (`tz`, minutes east of UTC),
so a picture taken at 23:30 on the 31st is not filed in the next month for
someone west of the server.

What counts as a picture or a video is decided by extension and MIME type in
`gallery.KindOf`.

## Uploads

`POST /api/gallery/uploads` is the vault's own upload with the destination
taken out of the client's hands: the handler rewrites each file's path to
`<upload root>/YYYY/MM/<name>` from the `mod-N` field and `tz`, then delegates
to the ordinary upload handler. Everything an upload does — streaming, partial
success, thumbnails sent alongside — is therefore the same code.

The vault never refuses a name that is taken; it stores `name (2).jpg`. That is
right for a person dragging files in and wrong for a backup, so
`POST /api/gallery/uploads/check` answers, for a list of `{name, size, mod}`,
whether a file of that name and size is already at the place an upload would
put it — or, failing that, anywhere on the timeline, which is where another
app ([Immich's](immich.md#checksums)) may have filed the same picture under
another month. It reads the index only.

## Thumbnails and previews

The grid uses `GET /api/files/{id}/thumb`: the vault's own 256px thumbnails, in
its per-folder packs. Gallery makes one for a picture that lacks it — in the
browser, where HEIC can be decoded — and stores it with
`PUT /api/files/{id}/thumb`, so SAND Vault's file list gets it too. One
thumbnail per file, whoever made it.

Larger previews are deliberately *not* in those packs. A pack is rewritten
whole when a thumbnail changes and is sized for list-view images; 1600px
pictures would make each pack tens of megabytes. Instead a preview is an
ordinary small vault file at
`<home>/.sand-gallery/previews/<first two characters of id>/<id>.jpg`:

- `PUT /api/gallery/files/{id}/preview` re-encodes what it is sent to at most
  1600px (`thumb.Fit`), exactly as a thumbnail is normalized, and refuses when
  the setting is off, the file is not a picture, or the file is restricted.
- `GET` serves it, behind the same readability check as the file's content.
- Items carry `preview: true` when one exists.
- `DELETE /api/gallery/files/{id}` deletes the file as the vault does, then its
  preview.

## Deleting

The page deletes with `POST /api/gallery/delete {"ids": [...]}`, one picture or
a selection alike. It answers `202` with a detached delete run — the same run
SAND Vault's own deletes are (`internal/server/erase_runs.go`) — so the
pictures are erased a few abreast (`Tuning.EraseWindow`) in one index write,
with no request held open. The page follows the run through
`GET /api/delete/runs`, stops or dismisses it with
`DELETE /api/delete/runs/{run}`, and on loading picks up any still going. IDs
that name nothing are reported as missing rather than failing the rest; a
selection none of which exists is answered `200` with nothing deleted.

The run counts pictures only. Their previews follow once the pictures are out
of the index, and only those of pictures that are actually gone, so a delete
stopped part-way keeps the previews of what it did not reach.

Previews are disposable: deleting the folder loses nothing that cannot be made
again.

## The Android app

`apps/gallery` follows `apps/android`: a `:core` module of plain Kotlin with
JVM tests, and a thin `:app` around it.

**The page.** `MainActivity` is a WebView on `<server>/gallery/`. The app opens
the session itself (`POST /api/vault/unlock`) and hands the WebView the session
cookie, so the page and the backup are one session and the password is typed
once. Navigation to anything that is not the server's origin goes to the
browser, because the page is given a bridge (`window.SandGalleryApp`) to open
the backup screen. When the app is resumed it checks the session and reopens a
vault that locked while idle.

**Backup** is three small pieces in `:core`:

| Piece | Contract |
|---|---|
| `BackupRules` | Which items the owner wants (`wants`), and whether a run may start under the current conditions (`blockedBy`) |
| `Ledger` | The keys (`name|size|taken`) this device has confirmed are in the vault. A convenience, never the truth |
| `BackupRun` | One pass: pending items oldest first, the server asked in pages which it holds, the rest sent one at a time; stops when told, reports what is left |

`BackupRun` talks to a `MediaSource` (the device) and a `BackupTarget` (the
server) — interfaces, so the whole pass is tested with fakes. `DeviceMedia`
implements the first over MediaStore; `VaultClient` the second over
`HttpURLConnection`, streaming the file as multipart so a film is never held in
memory, with the 256px thumbnail Android makes sent alongside.

Scheduling is WorkManager: a periodic pass every six hours, and a one-shot
armed on MediaStore's content URIs that fires when a picture is added. The
owner's conditions are WorkManager constraints (unmetered network, charging).
A worker is given about ten minutes; one that is stopped with files left asks
to be retried and the next resumes from the ledger.

The vault password is kept in SharedPreferences encrypted with an AES-GCM key
that lives in the Android keystore; the app is excluded from Android's backups.

## Testing

| Where | What |
|---|---|
| `internal/gallery` | Timeline grouping and zones, library edits, reference resolution, upload and preview paths |
| `internal/server/gallery_api_test.go` | Every route against a real vault on local "clouds" |
| `web/src/gallery/*.test.js` | Day grouping, layout arithmetic, EXIF dates, upload batching |
| `apps/gallery/core` | Rules, ledger, the backup pass with fakes, the client against a stand-in HTTP server |

`make test-gallery` runs the Kotlin tests without the Android SDK.
