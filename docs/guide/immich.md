# Immich on the vault

[Immich](https://github.com/immich-app/immich) is a photo library many people
already know their way around. `sand serve --immich-port` has the vault answer
as an Immich server, so Immich's own web page can be the way in: the same
timeline, albums and uploads as [SAND Gallery](gallery.md), in an interface
that is familiar.

Nothing is copied and nothing is kept twice. The pictures are the files in the
vault, the albums are SAND Gallery's albums, and an upload is filed where SAND
Gallery would file it. Either page shows what the other did.

> **Stage one: the web page.** This release answers the part of Immich's API
> that Immich's **web client** uses. The Immich phone app is not supported
> yet: it reads the library through a sync feed that is the next stage.
> Tested against Immich's web client at version `4.0.0-rc.0` (commit
> `9fb8ce7` of its `main` branch).

## Turning it on

```bash
sand serve --immich-port 2283 --immich-web /srv/immich-web
```

| Flag | Meaning |
|---|---|
| `--immich-port` | Port to answer Immich's API on. `2283` is the port Immich's own server uses. `0`, the default, turns it off |
| `--immich-web` | A folder holding Immich's web client as built. Without it the port answers the API alone. Defaults to `$SAND_IMMICH_WEB` |

It is a second port, on the same address as `--bind`, because Immich's page and
SAND Vault's page each expect to own `/` and `/api` of the address they are
served from. Put TLS in front of it exactly as for the main port
([Deployment](deployment.md#reverse-proxy-nginx--tls)); the page's live updates
use a WebSocket at `/api/socket.io/`, which the proxy has to pass through.

### Getting Immich's web client

SAND Vault does not ship Immich's page (it is Immich's, under AGPL-3.0); it
serves a copy you build. With Node 22+ and `pnpm`:

```bash
git clone https://github.com/immich-app/immich
cd immich
git checkout 9fb8ce76f51f86d7d84e876dc7628e8fc3f00278   # the commit tested against
pnpm install --filter 'immich-web...' --frozen-lockfile --ignore-scripts
(cd packages/sdk && pnpm build)
(cd web && pnpm build)
cp -r web/build /srv/immich-web
```

A release tag near it (`v4.0.0`) should serve as well, but is not what was
tested.

The folder must have `index.html` at its top; `sand serve` refuses to start
otherwise. A page built from a much newer Immich may ask for parts of the API
that are not answered here — the server log names each such request once
(`immich: no answer for GET /api/…`).

## Signing in

Open `http://<server>:2283`. Type **any email address** and the **vault
password**. There is one user, the vault's owner; the email is not checked.

Signing in unlocks the vault if it was locked, and the session is the vault's
own: it ends when the vault locks, from either page or by `--idle-timeout`.

## What works

| In Immich | On the vault |
|---|---|
| Timeline, scrubber by year and month | Every picture and video under the gallery's folders (`/Photos` until set otherwise), by the file's date |
| Opening a picture, next and previous | A 1600-pixel preview, drawn by the server and kept only if SAND Gallery's *larger thumbnails* is on |
| Playing a video | The file itself, streamed in ranges. Whether it plays is up to the browser — nothing is transcoded |
| Download | The original file |
| Upload | Filed at `<upload folder>/YYYY/MM/`, with a thumbnail drawn on arrival. The same file again — by name and size, or by content — is reported as a duplicate and not stored twice |
| Albums: create, rename, cover, add, remove, delete | SAND Gallery's albums. Deleting an album deletes no picture |
| Search | By file name and by folder path |
| Delete | **Erases the file from the vault**, as one of the vault's background delete runs: the request returns once the run has started, and SAND Vault's page shows it |

The first upload or album from Immich sets SAND Gallery up at `/Photos` if it
was not set up already. Looking never writes anything.

## What does not, and why

The vault keeps files, dates and albums. Where Immich wants more than that,
the answer is honest rather than pretend:

- **No bin.** Delete is permanent, and the page is told the bin is off.
- **Favourites, archive, locked folder, descriptions, ratings, tags, stacks,
  edits, changing a picture's date** — refused with a message
  ("SAND Vault does not keep …"); nothing is silently dropped. Their pages
  open and are empty.
- **People, places, the map, smart search, memories, duplicates detection** —
  need machine learning or EXIF indexing the server does not do. Switched off.
- **Sharing: partners, shared links, shared albums** — there is one user.
- **Downloading several pictures as one zip** — not yet; download them singly,
  or use SAND Vault's own page.
- **Video thumbnails** — the server cannot draw one, so a video that was
  stored without a thumbnail (every upload through Immich) has no tile
  picture. It still plays.
- **Camera details** in the info panel — only the file's name, size, date and,
  once the server has had the whole file, its pixel size.
- **Sub vaults** — the Immich port shows the main vault only.

Thumbnails for files that never had one (stored by `sand put`, say) are drawn
the first time they are looked at, so the first visit to an old month lays out
its tiles as squares and is slower than the second. JPEG, PNG, GIF and HEIC
can be drawn.
