# Immich on the vault

[Immich](https://github.com/immich-app/immich) is a photo library many people
already know their way around. `sand serve --immich-port` has the vault answer
as an Immich server, so Immich's own web page can be the way in: the same
timeline, albums and uploads as [SAND Gallery](gallery.md), in an interface
that is familiar.

Nothing is copied and nothing is kept twice. The pictures are the files in the
vault, the albums are SAND Gallery's albums, and an upload is filed where SAND
Gallery would file it. Either page shows what the other did.

> **What has been tried, and how.** Immich's **web client** has been driven
> against this in a real browser (version `4.0.0-rc.0`, commit `9fb8ce7` of
> its `main` branch). The **phone app**'s side — its sync feed, uploads and
> checksums — is built to Immich's published API and checked against that
> API's schema, response by response, but has **not yet been run against the
> app on a phone**. Treat the phone app as untried until you have tried it.

## Turning it on

### With the installer

`scripts/quickstart.sh` ([Installation](installation.md)) sets it up, on a new
install or an existing one:

```bash
curl -fsSL https://raw.githubusercontent.com/chinmay28/SandHarbor/main/scripts/quickstart.sh \
  | sudo SAND_IMMICH=1 SAND_IDLE_TIMEOUT=720h bash
```

| Variable | What it does |
|---|---|
| `SAND_IMMICH` | `1` answers Immich's API on port 8125; a number picks the port; `0` turns it off |
| `SAND_IDLE_TIMEOUT` | How long the vault stays unlocked with nobody using it (`720h`). Immich's phone app is signed out when the vault locks, so background backup wants this long. Leave it out to keep 30 minutes; `default` goes back to that |
| `SAND_IMMICH_BACKFILL` | `1` adds `--immich-backfill` ([One picture, stored once](#one-picture-stored-once)) |
| `SAND_IMMICH_WEB` | `build` clones Immich and builds its web page on this machine, after everything else is up — it wants Node 22 (installed if missing), a couple of gigabytes of memory, and several minutes on a small board. A failed build costs only the page. Or the full path of a copy built elsewhere. The phone app does not need the page |

All four are remembered: a later upgrade with the bare one-liner keeps them.
The installer already installs `ffmpeg`, which video thumbnails need.

### By hand

```bash
sand serve --immich-port 8125 --immich-web /srv/immich-web
```

| Flag | Meaning |
|---|---|
| `--immich-port` | Port to answer Immich's API on. `8125` follows SAND Vault's `8123` and SAND TV's `8124`. Any free port will do. `0`, the default, turns it off |
| `--immich-web` | A folder holding Immich's web client as built. Without it the port answers the API alone. Defaults to `$SAND_IMMICH_WEB` |
| `--immich-backfill` | Read, in the background, every picture whose SHA-1 the server has not learned yet. See [One picture, stored once](#one-picture-stored-once) |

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

Open `http://<server>:8125`. Type **any email address** and the **vault
password**. There is one user, the vault's owner; the email is not checked.

The account is named for the server, **SAND Vault v2026.12.…**, which is where
to read SAND Vault's version in Immich's phone app. The *Server Version* the
app shows is the version of Immich's API being spoken, not SAND Vault's: the
app chooses how to talk by it.

Signing in unlocks the vault if it was locked, and the session is the vault's
own: it ends when the vault locks, from either page or by `--idle-timeout`.
The timeout chosen in **Vault settings → Auto-lock** does not apply to it.

## What works

| In Immich | On the vault |
|---|---|
| Timeline, scrubber by year and month | Every picture and video under the gallery's folders (`/Photos` until set otherwise), by the file's date |
| Opening a picture, next and previous | A 1600-pixel preview, drawn by the server and kept only if SAND Gallery's *larger thumbnails* is on |
| Playing a video | The file itself, streamed in ranges. Whether it plays is up to the browser — nothing is transcoded |
| Download | The original file; several at once as a zip, written as it is read |
| Folders | The vault's folders that hold pictures, as Immich's folder view |
| Upload | Filed at `<photos folder>/2026/December/` — the year, then the month by name — with a thumbnail drawn on arrival. A file whose bytes the timeline already holds — under any name, in any folder — is reported as a duplicate and not stored twice |
| Albums: create, rename, cover, add, remove, delete | SAND Gallery's albums. Deleting an album deletes no picture |
| Search | By file name and by folder path |
| Delete | **Erases the file from the vault**, as one of the vault's background delete runs: the request returns once the run has started, and SAND Vault's page shows it |

### Albums in both apps

There is one list of albums. One made, renamed, filled or deleted in Immich is
that album in SAND Gallery, and the other way round:

- **SAND Gallery → Immich.** An Immich app that is signed in is told at once
  and brings its copy up to date; one that is closed catches up when it is
  next opened. Immich's web page shows the change when its album list is next
  loaded.
- **Immich → SAND Gallery.** SAND Gallery reads the list again whenever it
  comes back to the front and whenever Albums is opened, so an album made in
  Immich is there without restarting it.

An album's name is all that crosses over besides its pictures and its cover:
Immich's description, order and pin have nowhere to be kept (see below), and
an album sent with a description is refused rather than stored without it.
A restricted picture stays out of Immich's view of an album and in SAND
Gallery's: it is in Immich's [locked folder](#the-locked-folder) instead.

### The locked folder

Immich's **Locked Folder** is the vault's
[restricted files](vault-management.md#restricted-files-and-folders): the
pictures and videos under your photos folder that are marked restricted, and
the same marks SAND Vault shows with a 🔏.

- **The PIN is the restricted-files password.** Set it in either place. Immich
  asks for six digits, so a password set in SAND Vault that is anything else
  is one Immich's apps cannot type: the folder shows as having a PIN and none
  opens it. Change the password to six digits in **Vault settings ›
  Restricted files** (or `sand restricted passwd`) to use it from Immich.
- **Unlocking is for the phone that gave the PIN, and nothing else.** It does
  not open restricted files in SAND Vault's page, on the WebDAV drive, on a TV
  or in another signed-in Immich app — and opening them in SAND Vault does not
  unlock the folder on a phone. It lasts 15 minutes from the last time
  something in the folder was looked at, and ends when the app locks the
  folder again, signs out, or the PIN is changed.
- **Move to locked folder** in Immich marks the file restricted in the vault;
  **Remove from locked folder** unmarks it. A picture that is locked because
  its whole *folder* is restricted cannot be taken out on its own — Immich is
  told which folder, and the folder is unrestricted in SAND Vault.
- **Locked pictures are in no album and no search**, as in Immich. SAND
  Gallery's album still lists one; move it back out and it is in Immich's
  album again.
- **The phone knows what is locked before it is unlocked.** Immich's app keeps
  its own list of the library, and a locked picture is on it by name and date
  — what SAND Vault's own listing shows of a restricted file. The picture
  itself, and its thumbnail, are only sent once the PIN has been given.
  Anything the app has drawn while unlocked is the app's to keep or forget.
- **Five wrong PINs in a row start a wait**, 30 seconds and doubling to 15
  minutes, during which no PIN is tried — for every signed-in app, since a
  new sign-in costs a guesser nothing.
- **There is no way round a forgotten PIN.** Immich offers to reset one with
  the account password; here that is refused, as it is in SAND Vault.

### Where uploads go

Immich's apps have no way to ask which folder your photos belong in, so the
folder is the vault's setting: **Vault settings → Photos folder** in SAND Vault
shows it and changes it. It is the same folder SAND Gallery calls its upload
root, and both apps file under it the same way, so a month is one folder
whichever app sent the picture. Changing it moves nothing already stored.

If nothing has chosen a folder, the first upload or album from Immich sets the
library up at `/Photos`. Looking never writes anything.

A [storage policy](storing-files.md#storage-policies) on the photos folder, or
on a folder above it, holds for what Immich sends: uploads go to the policy's
default clouds, are replicated if it says so, and count against its quota. The
quota is shown in the app as the account's storage limit — the tightest one
standing over the photos folder, with everything that folder holds counted,
thumbnails included — and an upload that would pass it is refused with
Immich's "Quota has been exceeded!", so the app keeps the picture to send
again once there is room.

Uploads made before month folders were named sit in numbered folders
(`2026/12`). They stay on the timeline as they are. To fold them into the named
ones, open the photos folder in SAND Vault and use `🗂` → **File into folders by
date** → **Everything under it** (see [folder tools](folder-tools.md)).

## The phone app

Point the Immich app at `http://<server>:8125` and sign in the same way. It
keeps its own copy of the library and asks the server for what has changed
each time it wakes; the server remembers, for each signed-in app, what that
app has confirmed receiving, and sends the difference.

Three things to know:

- **The app is signed out when the vault locks.** A locked vault has no key
  in memory, so nothing can be served, and Immich's app treats that as an
  expired sign-in. Sign in again with the vault password. If the app is to
  back up in the background, give the server a long `--idle-timeout`
  (`--idle-timeout 720h`), which is a decision about how long the vault
  stays open, not about Immich. The **Auto-lock** setting in Vault settings
  does not shorten it: the app keeps the server's `--idle-timeout`, and the
  vault stays unlocked while the app is signed in.
- **A restart of the server signs every app out**, for the same reason.
- **Signing in again starts the app's copy afresh.** It is sent the whole
  library once more — descriptions, not pictures.

## One picture, stored once

SAND Gallery's phone app and Immich's can both back up the same camera roll.
Whichever reaches a picture first, the other does not store it again:

| First | Then | What happens |
|---|---|---|
| Immich | SAND Gallery | SAND Gallery asks the server before sending, by name and size. The server answers "held" for a file of that name and exact size anywhere on the timeline — not only in the month SAND Gallery would file it under, since the two apps do not always agree on a picture's date. **Nothing is sent.** |
| SAND Gallery | Immich | Immich's app compares SHA-1 checksums, so the server takes the SHA-1 of every picture as it arrives — through SAND Gallery, SAND Vault or Immich — and gives it to the app. **Nothing is sent.** |
| SAND Gallery, *before `--immich-port` was ever on* | Immich | The server has no SHA-1 for those pictures, so the app sends each **once**. The server sees the bytes are already stored, keeps nothing, and learns the SHA-1. After that the app knows. |

That last row is a one-time cost in the phone's upload, and nothing is ever
stored twice. To avoid it, start the server with `--immich-backfill`: it reads
each such picture out of the vault once, in the background, to learn its
SHA-1 — a download from your cloud accounts in place of an upload from the
phone. Use whichever is cheaper for you.

The checksums are kept in the vault, in `<photos folder>/.sand-gallery/immich/`,
encrypted like everything else.

## What does not, and why

The vault keeps files, dates and albums. Where Immich wants more than that,
the answer is honest rather than pretend:

- **No bin.** Delete is permanent, and the page is told the bin is off.
- **Favourites, archive, descriptions, ratings, tags, stacks,
  edits, changing a picture's date** — refused with a message
  ("SAND Vault does not keep …"); nothing is silently dropped. Their pages
  open and are empty.
- **People, places, the map, smart search, memories, duplicates detection** —
  need machine learning or EXIF indexing the server does not do. Switched off.
- **Sharing: partners, shared links, shared albums** — there is one user.
- **Video thumbnails need `ffmpeg`** on the server (`sudo apt install ffmpeg`).
  With it, a video's picture is a frame from its first second, and its length
  is shown; without it a video has no tile picture, and still plays. A
  video's size and length are measured when its picture is drawn and are
  forgotten when the server restarts.
- **Camera details** in the info panel — only the file's name, size, date and,
  once the server has had the whole file, its pixel size.
- **Sub vaults** — the Immich port shows the main vault only.
- **Restricted files that are not pictures or videos**, or are outside the
  photos folder — Immich shows media on the timeline and nothing else.
  Restricted pictures are in [the locked folder](#the-locked-folder).

Thumbnails for files that never had one (stored by `sand put`, say) are drawn
the first time they are looked at, so the first visit to an old month lays out
its tiles as squares and is slower than the second. JPEG, PNG, GIF and HEIC
can be drawn.
