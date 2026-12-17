package vault

import (
	"context"
	"fmt"
	"strings"
)

// Carrying out one of the organizer's plans, here rather than in a page.
//
// Two of the organizer's tools rearrange a tree: filing a folder by date
// (datesort.go) and flattening one (flatten.go). Each plans and changes
// nothing, and for a long time the browser ran what they planned — a request
// to make the folders, a request per two hundred moves, a request per folder
// left empty. That is the right shape for a plan of a few hundred rows and the
// wrong one for a camera roll of a hundred thousand: the run lives in a dialog
// that cannot be closed, on a phone that must not sleep, for as long as the
// index takes to be rewritten five hundred times.
//
// carryOut is those passes in the same order — make the folders, move the
// files, remove what the moves emptied — taken by the machine holding the
// index. Whichever tool planned it, it keeps what made the browser's run safe:
//
//   - The plan is taken once as the run starts. Both tools are idempotent, so
//     a run that is stopped, or dies with the process, is finished by asking
//     again: what it moved is settled and the rest is the new plan.
//   - Every batch it has counted is committed, and a batch begun is finished
//     even when the run is stopped under it.
//   - A row the vault will not apply is counted and named, and the rows around
//     it go ahead. Only a fault of the vault as a whole — locked, an index that
//     will not write — ends the run with an error.
//
// And it does the two things the browser could not, which are the whole of
// what a large run costs (the moves themselves are one field on each record):
//
//   - The index is written a bounded number of times, however large the plan.
//     It is written whole every time — at 108,000 files, a 150 MB file and
//     seconds of work — so a fixed batch made the cost of a run grow with the
//     square of the vault. See organizeBatchFor.
//   - Thumbnails are carried between folders' packs once, after the last
//     batch. A pack is one stored object of up to 2,048 pictures, some 30 MB
//     sent to every account, and carrying a batch's worth rewrote the folder
//     being emptied once per batch.

// OrganizeRun is where carrying out a plan has got to, and, once it is done,
// what it came to. Each tool's own report adds what it was asked (see
// DateFiling and FlattenRun).
type OrganizeRun struct {
	Path string `json:"path"`

	// Files is how many files the plan moves, and Done how many of them the
	// run has got through — moved or not. The bar is one over the other.
	Files int `json:"files"`
	Done  int `json:"done"`

	// Moved is how many are now where the plan put them, and Unmoved how many
	// the vault would not move: a name taken since the plan was made, a file
	// deleted from under it. Moved + Unmoved is Done.
	Moved   int `json:"moved"`
	Unmoved int `json:"unmoved"`

	// Folders is how many folders the run made, and Removed how many it took
	// away afterwards for holding nothing. Kept counts the ones it was to
	// remove and could not, because something was still in them.
	Folders int `json:"folders"`
	Removed int `json:"removed"`
	Kept    int `json:"kept"`

	// Notes keeps the first few reasons, one per file not moved or folder not
	// removed, each naming what it is about.
	Notes []string `json:"notes,omitempty"`

	// Current is the folder being moved into, as it reads from Path —
	// "2019/July" — or, between batches, what the run is doing instead.
	Current string `json:"current,omitempty"`

	// Stopped says the run was ended before it got through the plan. What it
	// did stands, and running the tool again picks up exactly what is left.
	Stopped bool `json:"stopped,omitempty"`
}

// organizePlan is a plan as carrying it out needs it, whichever tool made it.
type organizePlan struct {
	// path is the folder being organized; Current is read from it.
	path string

	// folders is what to make before anything moves — the ones not there yet.
	folders []string

	// moves is every file and where it goes, in the order to move them, and
	// was what each was called before, for naming one that is refused.
	moves []MoveOrder
	was   map[string]string

	// emptied is what the moves leave holding nothing, deepest first.
	emptied []string
}

const (
	// organizeBatch is the fewest moves that go to one index write, and
	// organizeWrites the most index writes a run of moves takes: a batch is
	// whichever is larger, a fixed count or a fixed share of the plan.
	//
	// A fixed batch of 500 at 108,000 files was 217 writes of the whole index
	// — about eleven minutes, where twenty writes is one. Twenty still moves
	// the bar every five percent, and stops within one batch of Stop.
	organizeBatch  = 500
	organizeWrites = 20

	// maxOrganizeNotes is how many reasons a run keeps.
	maxOrganizeNotes = 20
)

// organizeBatchFor is how many of a plan's moves go to one index write: at
// least organizeBatch, and enough that the plan takes at most organizeWrites.
func organizeBatchFor(moves int) int {
	return max(organizeBatch, (moves+organizeWrites-1)/organizeWrites)
}

// carryOut carries a plan out and says how it went. onProgress is called as
// the run starts, after the folders are made, around each batch of moves and
// before each pass that follows; it may be nil. batch is how many moves go to
// one index write, zero for organizeBatchFor.
//
// ctx done is a stop, not a failure: the batch in hand is finished, the
// pictures of what moved are carried, and the run returns what it did with
// Stopped set. An error is a fault of the vault as a whole part-way, and the
// OrganizeRun beside it is still what was done before it.
func (v *Vault) carryOut(ctx context.Context, scope Scope, plan organizePlan, prune bool, batch int, onProgress func(OrganizeRun)) (OrganizeRun, error) {
	run := OrganizeRun{Path: plan.path, Files: len(plan.moves)}
	report := func() {
		if onProgress == nil {
			return
		}
		at := run
		at.Notes = append([]string(nil), run.Notes...)
		onProgress(at)
	}
	note := func(line string) {
		if len(run.Notes) < maxOrganizeNotes {
			run.Notes = append(run.Notes, line)
		}
	}
	stopped := func() (OrganizeRun, error) {
		run.Stopped = true
		run.Current = ""
		return run, nil
	}
	report()

	// The folders first, in one write: nothing can be moved into a folder that
	// is not there, and all of them or none is the only answer worth having.
	if len(plan.moves) > 0 && len(plan.folders) > 0 {
		if err := v.Mkdirs(scope, plan.folders); err != nil {
			return run, fmt.Errorf("could not make the folders to move into: %w", err)
		}
		run.Folders = len(plan.folders)
		report()
	}

	if batch <= 0 {
		batch = organizeBatchFor(len(plan.moves))
	}
	// A batch begun is a batch finished: its index write is not the context's
	// to interrupt, and nor is carrying its pictures once Stop is pressed.
	whole := context.WithoutCancel(ctx)

	// The pictures are carried once, after the last batch or when the run is
	// stopped — each pack read once and written once. Until then a moved
	// file's picture is still in its old folder's pack, which only means its
	// new folder lists it without one for the length of the run.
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

	for start := 0; start < len(plan.moves); start += batch {
		if ctx.Err() != nil {
			carry()
			return stopped()
		}
		// The vault this is organizing has to still be open. A batch finds
		// its files by ID across every open vault, so a sub vault locked under
		// a run would otherwise read as a batch of files that had all gone
		// missing, one after another to the end of the plan. No carry: the
		// pictures are sealed under keys that have just left memory, and stay
		// in the old folder's pack — which is cosmetic.
		if err := v.scopeOpen(scope); err != nil {
			return run, fmt.Errorf("stopped after %d of %d files: %w", run.Done, run.Files, err)
		}
		orders := plan.moves[start:min(start+batch, len(plan.moves))]
		run.Current = relativeTo(orders[0].Dir, plan.path)
		report()

		moved, batchCarried, err := v.moveMany(orders)
		if err != nil {
			carry()
			return run, fmt.Errorf("stopped after %d of %d files: %w", run.Done, run.Files, err)
		}
		carried = append(carried, batchCarried...)
		run.Done += len(orders)
		run.Moved += moved.Moved
		run.Unmoved += len(moved.Refused) + len(moved.Missing)
		for _, line := range moved.Refused {
			note(line)
		}
		for _, id := range moved.Missing {
			note(plan.was[id] + ": no longer in the vault")
		}
		report()
	}

	// Before the clearing up, which drops the packs of the folders it removes
	// — and those are where the pictures are coming from.
	carry()

	// And then what the moves emptied, in one write. Nothing here can take a
	// file with it: a folder a refused move left something in is kept, and
	// named.
	if prune && len(plan.emptied) > 0 {
		if ctx.Err() != nil {
			return stopped()
		}
		run.Current = "clearing up the folders left empty"
		report()

		cleared, err := v.RemoveEmptyFolders(whole, scope, plan.emptied)
		if err != nil {
			return run, fmt.Errorf("the files are moved, but the folders left empty are still there: %w", err)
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

// scopeOpen reports whether a vault's index can be read and written now: nil,
// or why not — locked, or a sub vault that is.
func (v *Vault) scopeOpen(scope Scope) error {
	v.mu.RLock()
	defer v.mu.RUnlock()
	_, err := v.manifestForLocked(scope)
	return err
}

// relativeTo is a path as it reads from the folder being worked on, which is
// the only part of it worth showing beside that folder's name. The folder
// itself — where a flatten all the way moves everything — reads as nothing.
func relativeTo(full, base string) string {
	if full == base {
		return ""
	}
	if base == "/" {
		return strings.TrimPrefix(full, "/")
	}
	return strings.TrimPrefix(strings.TrimPrefix(full, base), "/")
}
