# SAND Gallery

SAND Gallery shows the pictures and videos already in a vault the way a photo
app does: one timeline by date, newest first, with albums on top. It is in the
spirit of Google Photos or Immich, with one difference that matters: **it does
not reorganize anything.** Your folders stay exactly as they are. The timeline
is a way of looking at them, an album is a list of links, and the only files
Gallery ever writes are the pictures you upload through it and one small folder
of its own.

It comes in two forms, and they are the same app:

- **In a browser**, at `/gallery/` on the machine running SAND Vault —
  `http://pi.local:8123/gallery/`. It can be installed to a phone's home screen
  or a desktop from the browser's menu.
- **SAND Gallery for Android**, which shows that same page and adds the one
  thing a page cannot do: backing the phone's pictures up by itself.

How it works inside is in [SAND Gallery design](../design/gallery.md).

## Installing

The page needs nothing: it is part of `sand serve` from this version on. Open
`/gallery/` on your server.

The Android app is built from `apps/gallery` — `make build-gallery`, with JDK 17
and the Android SDK — or downloaded as the `sand-gallery-apk` artifact of the
**SAND Gallery (Android app)** workflow run for a commit. It is not attached to
releases yet. It needs Android 10 or later.

## Connecting

Gallery needs what SAND Vault needs: the vault's address and its password.
There are no separate accounts. In a browser the address is the one you opened;
in the Android app you type it once (`192.168.1.20`, `pi.local:8123`,
`https://vault.example.com` all work) with the password, and the app remembers
both.

The first time, Gallery asks **where your photos are**: one folder in the
vault, `/Photos` unless you say otherwise. Everything in it and below it appears
on the timeline, new uploads are filed under it, and Gallery keeps its own
small folder inside it. You can show more folders later.

## The timeline

Every picture and video in the folders you chose, grouped by day. The date is
the file's own — when it was taken, as recorded when it was stored — not when
it was uploaded, so a folder of scans from 2009 sits in 2009. The years down
the right-hand side jump to a year.

Tap a picture to open it. It fills the screen and nothing else is drawn; swipe
or use the arrow keys to move through the rest, and Back closes it.

- **Pinch** to go closer (Ctrl-scroll on a desktop), drag to move about, and
  **double tap** to go closer and back.
- **Tap once** for everything else: the date, **which albums it is in**,
  **where the file lives in the vault**, and Add to album, Save (the original
  file) and Delete. Tap again to put them away.

Press and hold a picture, or use the circle at its corner, to select; with a
selection the bar at the top offers **Add to album** and **Delete**. Delete
means what it says: the file is erased from the vault, as it would be in SAND
Vault.

A delete is the vault's work, not the page's. A selection shows how far it has
got, with two choices: **Cancel**, which stops it and keeps whatever has not
been erased yet, and **Run in background**, which tucks it into a line above
the pictures. It carries on with the page closed, and is shown again when the
page is reopened. A single picture deleted from the viewer goes straight to
that line.

The bar moves when a whole picture is gone, and a picture is gone when every
account holding one of its parts has answered, so one slow account can hold a
delete at "0 done" for a while. What each delete came to is kept in the
**Activity log** under Settings (and under Vault settings in SAND Vault): when
it ran, how many pictures went, how long it took, and, on opening an entry,
how long each account took to answer. The log is a page at a time, newest
first; entries are dropped after 30 days, and it is stored encrypted beside
the vault. A delete inside a sub vault is logged without its names.

## Albums

An album is a named list of pictures. Adding a picture to an album does not
move or copy it, so:

- the same picture can be in any number of albums,
- deleting an album deletes nothing else,
- renaming or moving the file in SAND Vault does not drop it from its albums.

Albums are saved in the vault itself, in
`<photos folder>/.sand-gallery/gallery.json`, along with Gallery's settings. Any
device that opens the vault sees the same albums, and the file is backed up,
erasure-coded and encrypted like everything else in the vault.

The list is read again each time SAND Gallery comes back to the front and each
time Albums is opened, so an album made on another device shows up without a
restart. Where the server also answers [Immich's API](immich.md), these are
Immich's albums too: one made in either app is in the other.

## Uploading

**Upload** sends pictures to the vault and files each one by the year and month
it was taken:

```
/Photos/2026/December/IMG_20261219_1630.jpg
/Photos/2019/July/DSC_0042.jpg
```

The folder they go under — the **upload root** — is chosen in Settings and is
the photos folder to begin with. SAND Vault shows and changes the same setting
under **Vault settings → Photos folder**, and an Immich app files under it too.
The month is named the way SAND Vault's "file by date" names it, so the two
never make two folders for one month. The date comes from the picture's own EXIF
data where it has any, and the file's date otherwise.

## Backing up a phone

In SAND Gallery for Android, **Settings → This phone → Backup settings**:

| Setting | What it does |
|---|---|
| Back up automatically | New pictures are sent as they are taken, and everything already on the phone is sent once |
| Only on Wi-Fi | Waits for a network that is not metered. On by default |
| Only while charging | Waits for a charger |
| Include videos | Off leaves films on the phone |
| Folders on this phone | The phone's own albums — Camera, Screenshots, WhatsApp Images… With none ticked, only the camera's pictures are backed up |

Backup runs in the background, in slices, and carries on where it stopped
after a reboot or a lost connection. Before sending anything it asks the vault
what it already holds, so reinstalling the app, or backing up a second phone
that has some of the same pictures, does not store them twice. Nothing is ever
removed from the phone.

The app keeps the vault's password so that a backup can run when you are not
there to type it. It is stored encrypted under a key in the phone's hardware
keystore, and is left out of Android's own cloud backups.

## Thumbnails

The grid uses the vault's own thumbnails — the same 256-pixel ones SAND Vault
shows — so a picture has one thumbnail, whichever app made it first.

**Settings → Thumbnails → Also keep larger thumbnails** adds a 1600-pixel
preview of each picture, so one opens quickly on a slow link without fetching
a 12 MB original. They are made when a picture is uploaded or first opened, and
kept under `<photos folder>/.sand-gallery/previews/`. They cost a little
storage and can be deleted at any time; Gallery makes them again as needed.
Files marked restricted in SAND Vault never get one.

## What Gallery does not do

- **No faces, places or search by content.** It reads names and dates, not
  pictures.
- **No sharing links and no second user.** A vault has one owner.
- **No editing.** Pictures are stored as they are.
- **iPhone:** there is no iOS app. The page works in Safari and can be added to
  the home screen, with manual uploads; automatic backup is Android only.
