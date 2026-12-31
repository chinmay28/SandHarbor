# Storing files

How SAND Vault stores and retrieves a file, which date a file keeps, how to
choose the clouds and the m-of-n code a file is cut with, what to do about files
that went out short, how to keep a second copy (replication), and how moving and
renaming work. For the mechanism, see
[data-pipeline.md](../design/data-pipeline.md) and
[placement.md](../design/placement.md); for exact flags, the
[CLI reference](../reference/cli.md).

## What happens to a file

Every file is cut with an **m-of-n** erasure code: n shards, any m of which
rebuild it. The default is 2-of-3.

```
store:    file → zstd → m data shards + (n − m) parity shards (Reed–Solomon)
               → AES-256-GCM per shard → one shard to each of n accounts, in parallel

retrieve: ask all n accounts at once → first m to arrive win, the rest are cancelled
               → decrypt → decode → decompress → verify SHA-256 → your file
```

- An upload commits once **at least m** shards have landed. If fewer than m
  land, the ones that did are deleted rather than left behind.
- Reads are a race, so a slow or offline account costs nothing as long as m
  others answer.
- The code is systematic: the first m shards are the compressed file itself, cut
  into slices. With all of them, rebuilding is a concatenation; with any other m,
  the missing slices are solved for. With fewer than m, the file cannot be read.
- Large files go up in chunks (16 MB by default), each cut and sealed on its own,
  so reads can start anywhere in a file.

After every change, each account also gets `manifest.sand`, an encrypted copy of
the index, so that losing the vault file is survivable. Writes are batched: by
default at most one every five seconds (**Vault settings › Index backup**, or
`sand vault backup --every 30s`). See [recovery.md](recovery.md).

Under `sand serve` the vault file itself is written a few seconds behind
uploads, new folders and renames, once for however many arrived, so a folder
of thousands of files is a handful of index writes and not thousands. What
that means if the machine loses power, and how to turn it off, is in
[configuration](../reference/configuration.md#sand-serve).

## The date a file keeps

A file shows the modification time it had where it came from (the day the photo
was taken, not the day it was uploaded). The browser sorts by that date, the
WebDAV mount reports it, folder zips carry it, and it is written back onto a
machine you send the file to. Browser uploads, imports from a machine, and
`sand put` all keep it.

Older versions stamped every upload with the moment it landed. To fix files
stored that way, drop the same folder on the same place in the browser, or run
the same machine import again. Files already stored are not sent again. Any
that have the wrong date get it corrected in place, which is one index write
and touches no account. The banner says how many were corrected, and running it
again when the dates already match does nothing.

`sand put` of a name that already exists does not correct the date. It stores a
second copy named `name (2)`, or replaces the file with `--overwrite`.

## Placement policy

Any m shards plus the key rebuild a file, so m shards on one account would let
that account rebuild it. The policy decides whether that is allowed.

| Policy | Rule | With fewer accounts than shards |
|---|---|---|
| `strict` (default) | never two shards of a file on one account | 2 accounts: 2-of-3 is stored with two shards and no spare. 1 account: refused |
| `redundant` | always store every shard, doubling up if needed | survives an account going dark, but the account holding two shards can rebuild the file |

```bash
sand vault policy               # show
sand vault policy redundant     # change (applies to new uploads)
```

The policy is a vault-wide setting, and `sand vault init --policy` sets it at
creation. Under `redundant` with fewer than three accounts, the index backup is
refused (see [The tradeoff](recovery.md#the-tradeoff)).

## Which clouds a file goes to

When more accounts are connected than a file has shards, something picks which
ones it uses.

- **In the browser**, the upload dialog opens on the clouds the file is about
  to go to, and you can swap any of them. Each row shows how much that cloud
  already holds and how much more fits, and the dialog warns about any cloud
  that will not have room for its share (about 1/m of the file). See
  [accounts.md](accounts.md) for capacity and quotas.
- **A vault-wide default** sets what the dialog opens on. With none set, each
  file gets three clouds chosen at random, which spreads a vault evenly over
  more than three accounts.

```bash
sand vault defaults                                  # show
sand vault defaults usb-drive r2-cold nextcloud      # set
sand vault defaults --clear                          # back to random per upload
sand put report.pdf --accounts usb-drive,nextcloud   # this upload only
```

A selection is followed exactly. If you name two clouds, two shards are stored
and the file is reported as having no spare, rather than putting the third
somewhere you did not choose. Disconnecting an account removes it from the
default. A [sub vault](vault-management.md#sub-vaults) follows the vault's
default until it is given its own.

## Choosing m of n

Any m from 2 to n, and any n up to 255, is a valid code. The choice trades off
three things:

| Scheme | Storage (n/m) | Clouds that can go dark (n − m) | Clouds that must collude (m) |
|---|---|---|---|
| `2-of-3` | 1.50× | 1 | 2 |
| `3-of-5` | 1.67× | 2 | 3 |
| `2-of-5` | 2.50× | 3 | 2 |
| `4-of-6` | 1.50× | 2 | 4 |
| `6-of-9` | 1.50× | 3 | 6 |
| `6-of-10` | 1.67× | 4 | 6 |
| `20-of-30` | 1.50× | 10 | 20 |

The last column is how many accounts an attacker must hold together to rebuild
a file. Lowering m buys durability with that, not only with storage: 2-of-5
survives three losses, but any two accounts still rebuild the file, and each
holds half of it.

Rules:

- **m is never less than 2.** One shard per rebuild would be a whole copy on
  every account.
- **n is the number of clouds you pick.** Each cloud holds exactly one shard, at
  any width.
- **A count of clouds names a default code** from the 2m-of-3m family: 3 clouds
  is 2-of-3, 6 is 4-of-6, 9 is 6-of-9, which keeps storage at 1.5×. One or two
  clouds get 2-of-3, stored short. **Any other count (4, 5, 7, …) needs an
  explicit scheme**, or the upload is refused with a suggestion.
- More shards than clouds stores what fits and reports the file as short a
  spare. More clouds than shards is refused, so no cloud you picked ends up
  holding nothing.
- With nothing chosen, an upload is 2-of-3 on three clouds, however many are
  connected.

```bash
sand vault defaults box s3 drive dropbox onedrive proton              # 4-of-6 from now on
sand vault defaults box s3 drive dropbox onedrive --scheme 3-of-5
sand put taxes.pdf --accounts box,s3,drive,dropbox,onedrive --scheme 2-of-5
```

In the browser, the upload dialog's **Rebuild from _m_ of _n_ clouds** picker
shows what each choice stores, survives and needs to collude.

### Changing an existing file's code or clouds

`sand relocate` (**Move to other clouds**, or **⇄ Clouds** in the selection
bar) moves files onto the accounts you name:

- **Same width:** only the shards that have to move are copied, as the
  encrypted objects they already are. Nothing is decrypted.
- **Different width or scheme:** no shard carries over (2-of-3 shards are halves,
  4-of-6 shards are quarters), so each file is downloaded, cut again and
  uploaded whole.

```bash
sand relocate /taxes --accounts box,s3,drive,dropbox,onedrive,proton --dry-run
sand relocate /taxes --accounts box,s3,drive,dropbox,onedrive --scheme 3-of-5
```

`--dry-run` says which of the two will happen and what it costs. Each file
commits on its own, so a relocate is safe to interrupt and to repeat.

## Files that went out short

If a cloud is not answering while a file is being stored, the upload does not
fail. Two shards of three go out and the file is readable, but it has no spare,
and nothing goes back later to finish it.

The accounts panel counts these files at the bottom, for example
`4 files missing a spare part`. Click the line to open **Files missing a part**,
with the worst first. Each row shows the shards it has, coloured by account,
and an outlined square for each missing one. **⇄ Clouds** on a row opens the
cloud picker so you can swap the failed cloud for one that answers.

Putting a shard back is a rebuild, not a copy, because the missing shard is not
on any account to copy from. The estimate says `1 file to rebuild` and why:

```bash
sand relocate /holiday.mov --accounts box,s3,drive --dry-run
#   /holiday.mov is missing 1 of its 3 shards, so it has to be rebuilt rather
#   than moved — ...
```

A file with fewer than m shards recorded is listed in red with no repair
offered, unless it has a [replica](#replication), in which case the row offers
**↻ Replica**. `sand check` and a file's **Where the shards live** report the
same thing for one file.

To repair short files on a schedule, see
[maintenance.md](maintenance.md#a-folder-that-looks-after-itself). If a shard
went missing because an account was disconnected and reconnected, it may only
need re-recording, which costs nothing: see
[maintenance.md](maintenance.md#a-shard-a-disconnect-mislaid-reattach).

## Replication

Replication adds a second, independent placement for the folders you choose.
The same bytes are cut again under their own archive ID and the current key,
and written into a **replica folder** on each replication cloud. The original
shards are left as they are.

Replication clouds are accounts you have already connected. The replica folder
sits beside the folder that account's shards are in, never inside it, and it
is the only thing that tells replica objects apart from shards. An account that
keeps its shards at its root can't hold replicas until its shards have their own
folder.

- **One replication cloud** holds the **whole sealed file**. This is the only
  arrangement where one account holds a whole file. It is still encrypted, but
  that account plus the key is enough. The settings dialog says so.
- **Several replication clouds** cut the replica k-of-n like any other file, or
  `--scheme whole` for a whole copy on each.

```bash
sand replicate set --cloud r2-cold=sand-replica --cloud nas=/mnt/nas/replica \
    --cloud drive="Vault replicas" --scheme 2-of-3 --per-day 10G
sand replicate add /photos           # this folder and everything under it
sand replicate exclude /photos/raw   # keep a folder out, whatever its parent says
sand replicate remove /photos/raw    # back to following its parent
sand replicate status
sand replicate run                   # in the foreground; 'sand serve' does it on its own
sand replicate drop /photos/hike.jpg # erase one file's replica
sand replicate set --pause | --resume | --clear
sand get --from replica /photos/hike.jpg
```

In the browser:

- **Vault settings › Replication** sets the clouds, the replica folder on each,
  the code and a daily budget.
- A folder's **⋯** menu has **Replicate this folder**, and a file's has
  **Replicate this file** and **Drop the replica**. Each shows the cost before
  anything moves.
- Replicas are made while the vault is open, smallest file first and several
  files at once, at the pace you set. A replica is made again when the file's
  bytes change, when the key changes after a password change, or when the
  policy changes.
- A replication cloud that is down does not hold the others up. A k-of-n
  replica that reaches at least k clouds is kept: it reads back as it is, and
  is counted as replicated and **a shard short**. A cloud that refuses three
  writes in a row is left out for ten minutes at a time, and the panel names
  it. Once it takes writes again, only the missing shard is cut and written
  to it — the file is not copied again. The one case that waits is a file
  whose present replica is on more clouds than a new one could reach; that
  replica is kept until the cloud is back.
- Deleting a file erases its replica too. `--clear` keeps replicas on the
  current key and erases the ones on a retired key.

A replicated file shows a second, outlined group of badges after its shards.
**Where the shards live** checks each replica shard and says whether the replica
alone can rebuild the file. When you open, stream or download a file, **Read
from** lets you choose the shards, the replica, or **either** (the shards, with
the replica filling in any chunk they cannot give). A stream link made for the
replica keeps reading the replica.

### Rebuilding the shards from the replica

Reading from the replica keeps a file reachable, but it does not repair the
file. To rebuild the shards themselves, use **Move to other clouds** on a file,
folder or selection, set **Read from** to *the replica*, and tick the target
clouds. Each file that has a replica is read from it and written out as a fresh
set of shards. The old shards are erased wherever they can still be reached,
and the replica itself is not touched. The estimate counts the files in scope
that have no replica; those are left as they are.

```bash
sand relocate /photos --accounts box,s3,drive --from replica --dry-run
sand relocate /photos --accounts box,s3,drive --from replica
```

## Storage policies

A storage policy is a named set of rules for a folder. It is made once, in
**Vault settings › Storage policies**, and put on as many folders as you like
from a folder's **⋯** menu (**Storage policy**). A policy can say any of:

- **Default clouds** and the code (*m of n*) for files stored in the folder.
  Every way in follows it: the browser's upload dialog opens on them, and so do
  `sand put`, an import, a file saved through the
  [mounted drive](streaming.md) (WebDAV) and a picture sent by an
  [Immich](immich.md) app, neither of which has a dialog to ask in. Choosing clouds by hand for one upload still wins.
- **Replication**: replicate the folder, keep it out, or leave that to the
  folder's own setting and its parents'.
- **Replication clouds** of the policy's own, each with its replica folder.
  Replicas of files under the folder then go to these instead of the vault's
  replication clouds. The pace, the pause and the monthly meter stay the
  vault's, so [replication](#replication) has to be set up for any of it to run.
- **A quota**: the most the folder and everything under it may hold, counted
  in the files' own sizes (not what they take on the clouds).

A folder follows the **nearest** policy at or above it. What that policy leaves
unset follows the vault's settings, not a policy further up. A folder's own
**Replicate this folder** choice beats the policy on the same folder.

Quotas are the exception to "nearest": **every** quota at or above a folder
holds, and the tightest one decides. So a 10 GB quota on `/photos` still holds
inside `/photos/2024` when that folder has a 2 GB quota of its own, and a
quota inside another may not be larger than the one around it — assigning a
policy, editing one, or moving a folder that would make it so is refused.

A quota removes nothing. It refuses an upload, a copy or a move that would take
the folder past it, and says how much room is left; replacing a file counts only
what it grows by, and moving within the same quota'd folder is free. The mounted
drive answers `507 Insufficient Storage`. An Immich app is shown the quota over
its upload folder as its account's storage limit, and an upload past it is
refused the way Immich refuses one ("Quota has been exceeded!").

Default clouds apply to files stored from then on; files already there stay
where they are until the policy is **enforced**. In **Vault settings › Storage
policies**, each folder a policy is on has an **Enforce now** button. It opens
a precheck, worked out from the index without contacting a cloud, with one line
for each part of the policy:

- **Default clouds** — how many files would move onto the policy's clouds and
  how much would be copied. It is a
  [move to other clouds](#changing-an-existing-files-code-or-clouds): only the
  parts on the wrong cloud are copied.
- **Replication** — how many files get a replica. A file that already has its
  replica on the right clouds is left as it is, and one whose replica is only
  short of a shard gets that shard rather than a new replica. The replicas are
  made straight away instead of waiting their turn at the vault's pace; they
  are still counted against the replication meter.
- **Quota** — how full the folder is. A folder over its quota stays over:
  nothing is ever removed to enforce one.

Enforcing does only what is out of place, and when nothing is, it says so and
starts nothing. It runs as a background job on the server, one file at a time,
so the page can be closed. While it runs, the folder's line shows how far it
has got and a **Cancel** button. Cancelling keeps every file already moved or
replicated, and enforcing again does the rest. One job runs per folder.

When the policy cannot be enforced the button is disabled and the precheck says
why: one of the policy's clouds is not connected on this machine, the placement
policy does not allow the move, parts sit on a cloud that is gone, replication
is not set up or is paused, a replication cloud is being rested after refusing
writes, or the folder is over its quota. A folder inside with a policy of its
own is left out and enforced from its own line.

A policy travels with its folder when the folder is moved or renamed and goes
when the folder is deleted. Disconnecting a cloud takes it out of every
policy's default clouds, and a policy that replicated to it goes back to the
vault's replication clouds. Policies are for the main vault; sub vaults keep
their own defaults.

## Moving to another folder

The folder a file is in is a field in the encrypted index, and its shards are
named after the file's random archive ID. Moving a file therefore rewrites one
field and touches no account. A 4 GB film moves as fast as a note. A folder is
only a path in the index, so moving one carries everything under it in a single
write, including the thumbnails and film-details settings filed under it.

```bash
sand mv /draft.txt /final/published.txt   # move and rename
sand mv /draft.txt /final                 # into a folder, keeping its name
sand mv /photos/2024 /archive/2024        # a folder and everything in it
```

In the browser, use **→** on a row, **Move to another folder** in its **⋯**
menu, or **→ Folder** in the selection bar for several items. (**⇄ Clouds**
next to it is the other kind of move, which moves shards between accounts.)
The picker opens on the item's current folder and has **+ New folder here**.
A folder can't be moved inside itself. A name that is already taken in the
destination is refused one item at a time, and the rest of the selection still
moves.

## Renaming

Renaming is also an index write and touches no account. Use **Rename** in a
row's **⋯** menu, or `sand mv`:

```bash
sand mv /draft.txt /published.txt
sand mv /photos/2024 /photos/holiday
```

The dialog selects the name up to the extension, so typing keeps the `.mkv`. A
name is a single path segment: a `/` would make it a move, and the field says
so. A name that is already taken in the folder is refused.
