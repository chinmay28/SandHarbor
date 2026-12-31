# Immich API

`sand serve --immich-port` answers a subset of
[Immich](https://github.com/immich-app/immich)'s HTTP API over the vault, so
that Immich's clients can be a front end to it. Immich's web client has been
driven against it in a browser (its `4.0.0-rc.0`, commit `9fb8ce7`); the
phone app's side is built to Immich's OpenAPI description and checked against
it, and has not been run against the app itself. This page is how it is put
together; [the guide](../guide/immich.md) is how to use it.

## Why an API and not a mount

Three ways to put Immich in front of a vault were weighed:

| | What | Why not |
|---|---|---|
| Mount | Run real Immich with its upload folder on the vault's WebDAV share | Immich's Postgres, thumbnails and ML data would sit outside the vault, in the clear; two servers to run |
| Fork | Teach Immich's server a new storage backend | A fork of a fast-moving NestJS server to carry forever |
| **API** | Answer Immich's API from `sand` | Chosen: one binary, nothing outside the vault, and only the protocol to keep up with |

## Two packages

```
internal/immich      the protocol: routes, DTOs, cookies, the socket. No vault.
internal/server/immich.go   the adapter: a vault read as an immich.Library.
```

`internal/immich` knows Immich and nothing about vaults. It is written against
three small interfaces and tested against an in-memory fake of them:

```go
type Timeline interface { Months; Month; Asset; Find; Stats }
type Media    interface { Picture; Open; Store; Delete; Known }
type Albums   interface { Albums; Album; CreateAlbum; UpdateAlbum; DeleteAlbum; AddToAlbum; RemoveFromAlbum }
type Feed     interface { Snapshot }
type Locks    interface { LockState; SetPIN; RemovePIN; Unlock; Lock; SetLocked }
type Library  interface { Timeline; Media; Albums; Feed; Locks }

type Sessions interface { Login; Acquire; Peek; Logout }
```

The contract speaks in vault terms — an `Asset` has a name, a path, a size, a
date and maybe a shape — and `wire.go` turns that into Immich's JSON. A
`Library` reports errors as `ErrNotFound`, `ErrExists`, `ErrInvalid`,
`ErrNoPicture`, `ErrLocked`, `ErrWrongPIN` or `ErrNotElevated`, and the
handler picks the status Immich's clients expect for each (Immich answers a
missing asset with 400, not 404). Every call's context names the session
asking (`immich.SessionOf`), which is how a library knows whose locked folder
is open.

The adapter, `immichLibrary`, is thin on purpose: it reuses SAND Gallery's
pure code (`gallery.Timeline`, the library document, `UploadDir`) and the
server's existing seams — `editLibrary` for album changes, `launchErase` for
deletes, `thumb.Draw` for pictures. Those seams were cut out of the gallery's
HTTP handlers so both front ends share one implementation.

## A second listener

Immich's web client is a static single-page app that expects `/` and `/api`
at the root of its origin; so does SAND Vault's. They cannot share a mux, so
the Immich handler has its own `http.Server` on `--immich-port`, same bind
address, shut down with the main one. The web build is served from a folder
(`--immich-web`) and is not embedded: it is AGPL-3.0, large, and versioned by
Immich.

## Identity

| Immich | Vault |
|---|---|
| User | One fixed owner, a constant UUID. Not an admin: the admin pages would be all refusals |
| Login | Any email + the vault password → `Vault.Unlock` and a vault session |
| Access token | The vault session token, as `immich_access_token` (HttpOnly, SameSite=Strict), or in `x-immich-user-token`, `x-immich-session-token`, `Authorization: Bearer`, or `?sessionKey=` |
| Asset ID | The vault entry's ID (already a UUID) |
| Album ID | UUIDv5 of the gallery album's ID, resolved by scanning the handful of albums |
| Checksum | The file's SHA-1 where the server has learned it (see [Checksums](#checksums)), else the entry's SHA-256, which no client's SHA-1 will ever equal |

Requests hold the session for their length (`Acquire`), so the idle lock
cannot close the vault under a long upload. The socket only `Peek`s: an open
tab does not keep a vault unlocked.

Every non-GET with an `Origin` from another host is refused, as on the main
port. Media is served `private, no-store` with `nosniff` and a sandboxing
CSP; anything that is not an image or a video goes out as an attachment.

## The timeline

`GET /timeline/buckets` is `gallery.Months` and `GET /timeline/bucket` one
month of `gallery.Timeline`, in Immich's columnar form (one array per field,
every array the month's length). Days and months are cut in the server's time
zone, as SAND Gallery's page cuts them in the browser's.

The justified layout needs each tile's ratio before the image loads. The
vault does not record dimensions, so the ratio is read from the stored
thumbnail's JPEG header and cached in memory by content hash; a file with no
thumbnail yet is a square until first drawn. True pixel sizes are reported
only when the server has had the whole file in hand (on upload, or when
drawing), and are `null` otherwise — never the thumbnail's size.

Timelines the vault cannot have (favourites, bin, archive, a person, a tag, a
map box, another user) are answered empty without touching the vault.

## The locked folder

Immich's locked folder and the vault's restricted files
(`vault/restrict.go`) are the same idea — listed, and not read until a second
secret is given — and `server/immich_locked.go` ties them:

| Immich | Vault |
|---|---|
| The PIN (`/auth/pin-code`) | The restricted-files password |
| `visibility: "locked"` | A restricted picture or video on the gallery's timeline |
| `POST /auth/session/unlock` | `Vault.GrantRestricted` → a grant kept for that session token |
| `POST /auth/session/lock`, logout | The grant revoked |
| `PUT`/`PATCH /assets {visibility}` | `Vault.SetRestricted` on the file, or `grant.Unrestrict` |
| `GET /auth/status` | Password set? this session's grant live, and until when |

**Elevation is the session's.** Immich elevates one session for the PIN, and
so does this: the session is given a `vault.RestrictedGrant` and reads with it
(`ReadAs`). The vault's own gate — the one SAND Vault's page opens, for the
browser, the drive and the TV at once — is never opened by an Immich session
and never consulted for one: a session without a live grant is refused
(`media`, `items`) before any read, whether or not restricted files are open
in SAND Vault. A phone that was shown them in that window would keep what it
was shown.

**What a session that has not unlocked is told.** A locked asset is in
`Snapshot`, and so in the phone's sync feed, with its name, date and
`visibility: "locked"`: Immich's app draws its locked folder from its own
copy of the library, so a server that left them out would have an empty
folder on every phone. That is what SAND Vault's listing already shows of a
restricted file. Everything else is as if it were not there — the timeline,
albums and their counts, search, the folder view, statistics, and any request
by ID, which is Immich's 400 "not found or no access". `Known` and `Store`'s
duplicate check still count them, since saying "not held" would file an
unrestricted copy. The locked timeline itself is `401 "Elevated permission is
required"`, Immich's own answer, which sends a client to its PIN prompt.

**The PIN.** Immich's clients send exactly six digits, and the handler takes
nothing else. The vault's password is free-form; one that is not six digits
simply never matches, and the guide says so. Immich lets the account password
stand in for a forgotten PIN; that is refused, because there is no way round
the restricted-files password anywhere else.

**Guessing.** Six digits is a million tries and any session may make them, so
`pinGuard` weighs one try at a time and, after five wrong in a row, refuses to
weigh the next until a wait has passed — 30 seconds, doubling to 15 minutes.
It is one guard for the server rather than one per session, since sessions
are free to whoever has the vault password.

**Moving in and out** asks for elevation both ways, as Immich does. Moving in
is a mark on the file; a picture restricted by a folder is refused on the way
out with the folder's name. Albums are not edited: `immichResolver` leaves a
restricted picture out of Immich's view of an album, and SAND Gallery's keeps
it, so moving it back restores it. A mark made in SAND Vault's page reaches
signed-in apps through `tellImmich`.

## Writes

- **Upload** — multipart `assetData`; kind checked by `gallery.KindOf`; filed
  by `gallery.UploadDir` with `fileCreatedAt` as the entry's modified time. A
  file of the same name and size already at the destination, or any gallery
  file with the same SHA-256, answers `200 {status: "duplicate"}`. Otherwise
  `201`, a thumbnail is drawn, and `on_upload_success` goes out on the socket.
- **Delete** — there is no bin, and the config says so. IDs that are not
  pictures or videos are ignored; the rest become one detached erase run, and
  stored previews follow them.
- **Albums** — edits to the gallery's library document. Immich's page creates
  an album before naming it, so an empty name becomes "Untitled", "Untitled
  (2)", ….
- **Anything the vault cannot keep** is `400 "SAND Vault does not keep …"`.
  Accepting and forgetting a favourite would be a lie the page would show
  until its next reload.

## The phone's sync feed

Immich's phone app does not page through a timeline. It keeps a copy of the
library in a local database and calls `POST /sync/stream` for what changed:
a line of JSON per change, each with an `ack` the app posts back
(`POST /sync/ack`) once the change is in its database. Immich's server
answers from audit tables in Postgres. A vault has no change log — it knows
what it holds, not what happened.

So `sync.go` keeps, **per session**, what that session's app has acknowledged
holding — a map from key (`asset:<id>`, `album:<id>`, `link:<album>/<asset>`,
…) to a 64-bit digest of the JSON it was sent — and each stream is the
difference between that and a `Library.Snapshot`:

- in the snapshot, not held or held under another digest → an upsert line;
- held, not in the snapshot → a delete line (or silently dropped, for kinds
  the app deletes by cascade: an asset's details, an album's owner);
- acks are `<Type>|<stream>-<sequence>`. Acknowledging line *n* of the
  current stream marks lines 0…*n* as held. An ack for another stream is
  ignored.

That makes the feed safe against the ways a phone stops: lines sent but never
acknowledged are not assumed to have arrived and go out again next time
(upserts and deletes are both idempotent). The state lives exactly as long
as the session — a new sign-in, a restart or a lock means a new session,
and the app begins from nothing, which is also what the app does on its side.
There is nothing to persist and nothing to go stale. The cost is memory:
one small map entry per asset per signed-in app.

Sent: the owner (`AuthUserV2`, `UserV1`), assets and their details
(`AssetV2`, `AssetExifV1`), albums, their owner and their contents
(`AlbumV3`, `AlbumUserV1`, `AlbumToAssetV1`), the owner's preferences
(`UserMetadataV1`), and `SyncCompleteV1`. Partners, memories, stacks, people
and faces are asked for and have nothing to send. Lines go out in Immich's
own order, so nothing arrives before what it hangs off.

After any change made through this API — a picture or an album — the socket
carries `on_album_update`, which the phone app takes as "sync now" and the web
page does not listen for.

**Albums changed in SAND Gallery.** The library has two front ends, and an
app that keeps its own copy has to hear of the other's changes. So
`immich.Handler` has one method besides `ServeHTTP`:

```go
func (h *Handler) Changed()   // "the Library changed by another hand: ask again"
```

`Server.changeLibrary` — every album and settings write from SAND Gallery —
calls it through `tellImmich` when the write was to the main vault, and the
signed-in apps get the same `on_album_update`. In the other direction there
is no socket to SAND Gallery's page: it reads the album list again when it
comes back into view and when Albums is opened, and redraws only if the list
differs (`web/src/gallery/albums.js`).

## Checksums

Immich's app decides what to back up by comparing its files' SHA-1s with the
`checksum` of each asset it has been sent. The vault's checksum is a SHA-256.
A wrong checksum is not cosmetic: the app would send every picture again on
every backup run.

`immich_sums.go` therefore records a file's SHA-1 whenever the server has the
plaintext in hand anyway:

| When | Where |
|---|---|
| An upload through Immich | `immichLibrary.Store`, one pass computing SHA-256 and SHA-1 |
| An upload through SAND Gallery or SAND Vault, while Immich is served | `Server.noteMediaUpload`, from the multipart spool, in both upload handlers |
| A file read whole to draw its picture | `immichLibrary.original` |
| On request | `--immich-backfill`: one background pass over files that lack one |

They are stored **in the vault**, keyed by SHA-256, as append-only batches
(`<home>/.sand-gallery/immich/sums-<time>.txt`, lines of `sha256 sha1`),
written at most every 15 seconds and folded into one file past 32. Keyed by
content, they survive renames and moves. Losing a batch (a crash inside the
15 seconds) costs one re-send of those pictures, which is found to be a
duplicate and re-records the SHA-1: the scheme converges without being
transactional.

**Duplicates across apps.** `Store` treats an upload as a duplicate when any
timeline file has its size and SHA-256 — content, not name or folder. In the
other direction `POST /api/gallery/uploads/check` (SAND Gallery's "need I send
this?") now answers "held" for a file of the same name and exact size
*anywhere* on the timeline, not only at the path it would be filed under:
Immich files by the date a picture was taken, in the server's time zone,
SAND Gallery by the file's date in the phone's, so the path alone would miss.

## Video

`thumb.VideoFrame` takes a frame with `ffmpeg` when the machine has it.
ffmpeg must seek (a phone's MP4 keeps its index at the end), so a pipe will
not do, and a temporary file would put a decrypted film on disk. It is handed
a URL instead: a listener on `127.0.0.1`, open for the one command, serving
the file in ranges at a 128-bit random path. ffmpeg reads the index and one
frame — a few ranges of the film, straight from the vault's chunked reader.
The frame is then drawn like any picture; the video's size and length come
from the same run and are cached in memory.

## The socket

Immich's page opens socket.io at `/api/socket.io/`, WebSocket transport only.
`socket.go` speaks the few packets that needs — engine.io open, ping/pong,
socket.io connect, and server-to-client events — over
`golang.org/x/net/websocket`. It sends `on_server_version` on connect,
`on_upload_success` and `on_asset_delete_many` as they happen, and closes when
its session ends.

## What is not answered

Unknown `/api/` paths are `404` in Immich's error shape and logged once per
route, IDs replaced by `{id}`, so a newer client's needs show up in the log
rather than as a blank page.

Not built: a credential that outlives a lock. A phone app's token is the
vault session, so it dies when the vault locks; letting a stored token reopen
a vault would be a change to the vault's security model, not to this API.
