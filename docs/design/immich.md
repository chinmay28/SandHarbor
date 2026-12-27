# Immich API

`sand serve --immich-port` answers a subset of
[Immich](https://github.com/immich-app/immich)'s HTTP API over the vault, so
that Immich's clients can be a front end to it. The first stage, described here,
covers what Immich's web client asks for (checked against its `4.0.0-rc.0`,
commit `9fb8ce7`). This page is how that is put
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
type Media    interface { Picture; Open; Store; Delete }
type Albums   interface { Albums; Album; CreateAlbum; UpdateAlbum; DeleteAlbum; AddToAlbum; RemoveFromAlbum }
type Library  interface { Timeline; Media; Albums }

type Sessions interface { Login; Acquire; Peek; Logout }
```

The contract speaks in vault terms — an `Asset` has a name, a path, a size, a
date and maybe a shape — and `wire.go` turns that into Immich's JSON. A
`Library` reports errors as `ErrNotFound`, `ErrExists`, `ErrInvalid`,
`ErrNoPicture` or `ErrLocked`, and the handler picks the status Immich's
clients expect for each (Immich answers a missing asset with 400, not 404).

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
| Checksum | The entry's SHA-256. Immich's is SHA-1, so the client's pre-upload check is answered "accept" and duplicates are found on arrival |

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

Timelines the vault cannot have (favourites, bin, archive, locked, a person, a
tag, a map box, another user) are answered empty without touching the vault.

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
rather than as a blank page. Next stage: the mobile app's `/sync/stream` feed,
then video poster frames and multi-file download.
