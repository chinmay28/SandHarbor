package vault

import (
	"context"
	"fmt"
	"strings"
)

// Filing a folder by date, carried out here rather than by whoever asked.
//
// DateSort plans and changes nothing (see datesort.go), and for a long time
// the browser ran what it planned: a request to make the folders, a request
// per few hundred moves, a request per folder left empty. That is the right
// shape for a plan of a few hundred rows and the wrong one for a camera roll
// of a hundred thousand, because the run then lives in a page — a dialog that
// cannot be closed, a phone that must not sleep, a connection that must not
// drop for as long as the index takes to be rewritten five hundred times.
//
// FileByDate is the same three passes in the same order — make the folders,
// move the files into them, remove what the moves emptied — taken by the
// machine holding the index, so nothing has to stay open for them. It is built
// from the pieces the browser was calling and keeps what made those safe:
//
//   - The plan is DateSort's, taken once as the run starts. Filing is
//     idempotent, so a run that is stopped, or that dies with the process, is
//     finished by asking again: what it filed is settled and the rest is the
//     new plan.
//   - Moves go a batch to an index write (MoveMany), and every batch that has
//     been counted is committed. A batch begun is finished, pictures and all,
//     even when the run is stopped under it.
//   - A row the vault will not apply is counted and named, and the rows around
//     it go ahead. Only a fault of the vault as a whole — locked, an index that
//     will not write — ends the run with an error.

// DateFileOptions is what to file and how finely, and whether to clear up
// afterwards.
type DateFileOptions struct {
	DateSortOptions

	// Prune removes the folders the moves leave holding nothing, deepest
	// first — DatePlan.Emptied, in one write (RemoveEmptyFolders). One that
	// turns out to still hold something is kept rather than taken.
	Prune bool

	// batch is how many moves go to one index write; zero is dateFileBatchFor.
	// Here for tests, which want a run of several batches without storing
	// thousands of files to get one.
	batch int
}

// DateFiling is where a run has got to, and, once it is done, what it came to.
type DateFiling struct {
	Path  string `json:"path"`
	Grain string `json:"grain"`
	Deep  bool   `json:"deep"`

	// Files is how many files the plan moves, and Done how many of them the
	// run has got through — filed or not. The bar is one over the other.
	Files int `json:"files"`
	Done  int `json:"done"`

	// Filed is how many are now in the folder their date names, and Unfiled
	// how many the vault would not move: a name taken since the plan was made,
	// a file deleted from under it. Filed + Unfiled is Done.
	Filed   int `json:"filed"`
	Unfiled int `json:"unfiled"`

	// Folders is how many folders the run made, and Removed how many it took
	// away afterwards for holding nothing. Kept counts the ones it was to
	// remove and could not.
	Folders int `json:"folders"`
	Removed int `json:"removed"`
	Kept    int `json:"kept"`

	// Notes keeps the first few reasons, one per file not filed or folder not
	// removed, each naming what it is about.
	Notes []string `json:"notes,omitempty"`

	// Current is the folder being filed into, as it reads from Path —
	// "2019/July" — or, once the moves are over, that it is clearing up.
	Current string `json:"current,omitempty"`

	// Stopped says the run was ended before it got through the plan. What it
	// did stands, and filing again picks up exactly what is left.
	Stopped bool `json:"stopped,omitempty"`
}

const (
	// dateFileBatch is the fewest moves that go to one index write, and
	// dateFileWrites the most index writes a run of moves takes: a batch is
	// whichever is larger, a fixed count or a fixed share of the plan.
	//
	// The index is written whole every time, so its cost grows with the vault
	// rather than with the batch. On a vault of 108,000 files one write is a
	// 150 MB file and seconds of work, and a fixed batch of 500 was 217 of
	// them — most of an hour on a small home server, for a change to one
	// field of each record. Twenty writes bounds that to twenty whatever the
	// size of the folder, and still moves the bar every five percent and
	// stops within one batch of Stop being pressed.
	dateFileBatch  = 500
	dateFileWrites = 20

	// maxDateFileNotes is how many reasons a run keeps.
	maxDateFileNotes = 20
)

// FileByDate files dir by the date each file was last modified — plans it with
// DateSort and carries the plan out — and says how it went. onProgress is
// called as the run starts, after the folders are made, around each batch of
// moves and before the clearing up; it may be nil.
//
// ctx done is a stop, not a failure: the batch in hand is finished, and the
// run returns what it did with Stopped set. An error means the run could not
// start (no such folder, a grain it does not know) or the vault as a whole
// failed part-way, and then the DateFiling returned beside it is still what
// was done before it did.
func (v *Vault) FileByDate(ctx context.Context, scope Scope, dir string, opts DateFileOptions, onProgress func(DateFiling)) (DateFiling, error) {
	plan, err := v.DateSort(scope, dir, opts.DateSortOptions)
	if err != nil {
		return DateFiling{}, err
	}

	run := DateFiling{Path: plan.Path, Grain: plan.Grain, Deep: plan.Deep, Files: len(plan.Moves)}
	report := func() {
		if onProgress == nil {
			return
		}
		at := run
		at.Notes = append([]string(nil), run.Notes...)
		onProgress(at)
	}
	note := func(line string) {
		if len(run.Notes) < maxDateFileNotes {
			run.Notes = append(run.Notes, line)
		}
	}
	report()

	if len(plan.Moves) == 0 {
		return run, nil
	}

	// The folders first, in one write: nothing can be moved into a folder that
	// is not there, and all of them or none is the only answer worth having.
	var missing []string
	for _, f := range plan.Folders {
		if !f.Exists {
			missing = append(missing, f.Path)
		}
	}
	if err := v.Mkdirs(scope, missing); err != nil {
		return run, fmt.Errorf("could not make the folders to file into: %w", err)
	}
	run.Folders = len(missing)
	report()

	batch := opts.batch
	if batch <= 0 {
		batch = dateFileBatchFor(len(plan.Moves))
	}
	// A batch begun is a batch finished: its index write is not the context's
	// to interrupt, and nor is carrying its pictures once somebody has pressed
	// Stop.
	whole := context.WithoutCancel(ctx)

	// The pictures are carried once, after the last batch, rather than with
	// each one: a folder's pack is a single stored object, so carrying a
	// batch's worth rewrites the whole pack — up to 2,048 pictures, some
	// 30 MB, sent to every account — and the folder being filed out of loses
	// pictures in every batch. Once at the end, each pack is read once and
	// written once. Until then a moved file's picture is still in its old
	// folder's pack, which only means its new folder lists it without one for
	// the length of the run; whichever way the run ends, carry is called.
	var carried []thumbCarry
	carry := func() {
		if len(carried) == 0 {
			return
		}
		run.Current = "moving the thumbnails"
		report()
		v.carryThumbs(whole, carried)
		carried = nil
	}

	for start := 0; start < len(plan.Moves); start += batch {
		if ctx.Err() != nil {
			carry()
			run.Stopped = true
			run.Current = ""
			return run, nil
		}
		// The vault this is filing has to still be open. MoveMany finds its
		// files by ID across every open vault, so a sub vault locked under a
		// run would otherwise read as a batch of files that had all gone
		// missing, one after another to the end of the plan.
		if err := v.scopeOpen(scope); err != nil {
			// No carry: the pictures are sealed under keys that have just
			// left memory. They stay in the old folder's pack, which is
			// cosmetic, and are drawn again where they are missing.
			return run, fmt.Errorf("stopped after %d of %d files: %w", run.Done, run.Files, err)
		}
		moves := plan.Moves[start:min(start+batch, len(plan.Moves))]

		orders := make([]MoveOrder, len(moves))
		names := make(map[string]string, len(moves))
		for i, m := range moves {
			orders[i] = MoveOrder{ID: m.ID, Dir: m.To, Name: m.As}
			names[m.ID] = JoinPath(m.Dir, m.Name)
		}
		run.Current = relativeTo(moves[0].To, plan.Path)
		report()

		moved, batchCarried, err := v.moveMany(orders)
		if err != nil {
			carry()
			return run, fmt.Errorf("stopped after %d of %d files: %w", run.Done, run.Files, err)
		}
		carried = append(carried, batchCarried...)
		run.Done += len(moves)
		run.Filed += moved.Moved
		run.Unfiled += len(moved.Refused) + len(moved.Missing)
		for _, line := range moved.Refused {
			note(line)
		}
		for _, id := range moved.Missing {
			note(names[id] + ": no longer in the vault")
		}
		report()
	}

	// Before the clearing up, which drops the packs of the folders it removes
	// — and those are where the pictures are coming from.
	carry()

	// And then what the moves emptied, in one write. Nothing here can take a
	// file with it: a folder a refused move left something in is kept, and
	// named.
	if opts.Prune && len(plan.Emptied) > 0 {
		if ctx.Err() != nil {
			run.Stopped = true
			run.Current = ""
			return run, nil
		}
		run.Current = "clearing up the folders left empty"
		report()

		cleared, err := v.RemoveEmptyFolders(whole, scope, plan.Emptied)
		if err != nil {
			return run, fmt.Errorf("the files are filed, but the folders left empty are still there: %w", err)
		}
		run.Removed = len(cleared.Removed)
		run.Kept = len(cleared.Kept)
		for _, line := range cleared.Kept {
			note(line)
		}
	}

	run.Current = ""
	return run, nil
}

// dateFileBatchFor is how many of a plan's moves go to one index write: at
// least dateFileBatch, and enough that the plan takes at most dateFileWrites.
func dateFileBatchFor(moves int) int {
	return max(dateFileBatch, (moves+dateFileWrites-1)/dateFileWrites)
}

// scopeOpen reports whether a vault's index can be read and written now: nil,
// or why not — locked, or a sub vault that is.
func (v *Vault) scopeOpen(scope Scope) error {
	v.mu.RLock()
	defer v.mu.RUnlock()
	_, err := v.manifestForLocked(scope)
	return err
}

// relativeTo is a path as it reads from the folder being worked on, which is
// the only part of it worth showing beside that folder's name.
func relativeTo(full, base string) string {
	if base == "/" {
		return strings.TrimPrefix(full, "/")
	}
	return strings.TrimPrefix(strings.TrimPrefix(full, base), "/")
}
