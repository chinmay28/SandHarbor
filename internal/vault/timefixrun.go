package vault

import (
	"context"
	"errors"
	"path"
)

// Fixing a folder's timestamps, carried out here rather than by whoever asked:
// the plan is TimeFixes' (timefix.go), and this carries it out in the order
// and the writes a large one needs.
//
// The page used to run it a batch to a request — two hundred names, or eight
// files opened — and every request was a write of the whole index. The names
// were cheap. The files opened were not: a camera roll of a hundred thousand
// photographs with nothing in their names is twelve thousand requests, each
// re-sealing an index the size of the vault to record eight dates, over hours
// of reading during which the dialog could not be closed.
//
// So the two halves are carried out as they cost:
//
//   - Every date a name states is set in one index write, first: certain,
//     and no account is asked.
//   - The files to open are read a few at a time, and what they say is
//     written at most every timeFlushFor reads — about twenty writes however
//     many files, as moving takes (organizeBatchFor). A run stopped, or the
//     process ending, loses at most the reads since the last write, and fixing
//     again reads those again: a file put right agrees with itself, so it is
//     settled the second time.

// TimeFixRunOptions is which files to look at, in whose time, and whether to
// open the ones whose name says nothing.
type TimeFixRunOptions struct {
	TimeFixOptions

	// Read opens the pictures and videos with no date in their name and
	// corrects them from the date inside. Off, only names are read.
	Read bool

	// chunk is how many files are opened between two reports, and flush how
	// many reads go to one index write; zero is the default. Here for tests.
	chunk, flush int
}

// TimeFixRun is where fixing a folder's timestamps has got to, and, once it is
// done, what it came to.
type TimeFixRun struct {
	Path string `json:"path"`
	Deep bool   `json:"deep"`
	Read bool   `json:"read"`

	// Files is how many files the run will set or open, and Done how many it
	// has got through. Named is how many of them are set from their name, and
	// go first.
	Files int `json:"files"`
	Done  int `json:"done"`
	Named int `json:"named"`

	// Fixed is the files given a corrected time. Settled is the files found
	// already right, Undated the ones opened and found to carry no date, and
	// Failed the ones that could not be read back or are no longer in the
	// vault. A correction read is counted in Fixed once it is written, so
	// Fixed + Settled + Undated + Failed is Done when the run ends, and short
	// of it by the corrections waiting to be written while it goes.
	Fixed   int `json:"fixed"`
	Settled int `json:"settled"`
	Undated int `json:"undated"`
	Failed  int `json:"failed"`

	// Notes keeps the first few reasons a file failed, each naming the file.
	Notes []string `json:"notes,omitempty"`

	// Current is the folder of the file being opened, as it reads from Path,
	// or what the run is doing instead.
	Current string `json:"current,omitempty"`

	// Stopped says the run was ended before it got through the plan.
	Stopped bool `json:"stopped,omitempty"`
}

// timeChunk is how many files are opened between two reports: a few per
// reader, so the bar moves every few seconds and Stop is not waited on long.
const timeChunk = 4 * timeReaders

// timeFlushFor is how many reads go to one index write.
func timeFlushFor(reads int) int { return organizeBatchFor(reads) }

// RunTimeFix plans dir's timestamps with TimeFixes and carries the plan out,
// and says how it went. onProgress is called as the run starts, after the
// names, and after each handful of files opened; it may be nil.
//
// ctx done is a stop, not a failure: what was read is written, and the run
// returns what it did with Stopped set. An error means the run could not
// start (no such folder, an offset out of range) or the vault as a whole
// failed — locked, an index that would not write — and the TimeFixRun beside
// it is what had been written before.
func (v *Vault) RunTimeFix(ctx context.Context, scope Scope, dir string, opts TimeFixRunOptions, onProgress func(TimeFixRun)) (TimeFixRun, error) {
	plan, err := v.TimeFixes(scope, dir, opts.TimeFixOptions)
	if err != nil {
		return TimeFixRun{}, err
	}
	loc, err := opts.location()
	if err != nil {
		return TimeFixRun{}, err
	}

	readable := plan.Readable
	if !opts.Read {
		readable = nil
	}
	run := TimeFixRun{
		Path: plan.Path, Deep: plan.Deep, Read: opts.Read,
		Files: len(plan.Fixes) + len(readable), Named: len(plan.Fixes),
	}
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
	report()

	if len(plan.Fixes) > 0 {
		if ctx.Err() != nil {
			run.Stopped = true
			return run, nil
		}
		run.Current = "setting the dates the names state"
		report()
		orders := make([]TimeOrder, len(plan.Fixes))
		was := make(map[string]string, len(plan.Fixes))
		for i, fix := range plan.Fixes {
			orders[i] = TimeOrder{ID: fix.ID, Modified: fix.To}
			was[fix.ID] = JoinPath(fix.Dir, fix.Name)
		}
		set, err := v.SetTimes(orders)
		if err != nil {
			return run, err
		}
		run.Done += len(orders)
		run.Fixed += set.Fixed
		run.Failed += len(set.Missing)
		// An order the vault found already right — set since the plan was
		// made — is settled, as a file opened and found right is.
		run.Settled += len(orders) - set.Fixed - len(set.Missing)
		for _, id := range set.Missing {
			note(was[id] + ": no longer in the vault")
		}
		run.Current = ""
		report()
	}

	chunk, flush := opts.chunk, opts.flush
	if chunk <= 0 {
		chunk = timeChunk
	}
	if flush <= 0 {
		flush = timeFlushFor(len(readable))
	}

	// The corrections read and not yet written, and how many reads since the
	// last write.
	var pending []TimeOrder
	var sinceWrite int
	write := func() error {
		sinceWrite = 0
		if len(pending) == 0 {
			return nil
		}
		set, err := v.SetTimes(pending)
		if err != nil {
			return err
		}
		run.Fixed += set.Fixed
		// Found right between the read and the write, or gone: settled
		// either way, as FixTimesFromContent counts them.
		run.Settled += len(pending) - set.Fixed
		pending = nil
		return nil
	}
	stopped := func() (TimeFixRun, error) {
		if err := write(); err != nil {
			return run, err
		}
		run.Stopped, run.Current = true, ""
		return run, nil
	}

	for start := 0; start < len(readable); start += chunk {
		if ctx.Err() != nil {
			return stopped()
		}
		if err := v.scopeOpen(scope); err != nil {
			return run, err
		}
		batch := readable[start:min(start+chunk, len(readable))]
		run.Current = relativeTo(batch[0].Dir, plan.Path)
		report()

		ids := make([]string, len(batch))
		names := make(map[string]string, len(batch))
		for i, c := range batch {
			ids[i] = c.ID
			names[c.ID] = path.Join(c.Dir, c.Name)
		}
		read, err := v.readDates(ctx, ids, loc)
		if err != nil {
			return run, err
		}
		for _, r := range read {
			if r.outcome == dateFailed && ctx.Err() != nil && errors.Is(r.err, ctx.Err()) {
				// Not read because the run was stopped under it: not done,
				// and not a failure. Fixing again reads it.
				continue
			}
			run.Done++
			sinceWrite++
			switch r.outcome {
			case dateOff:
				pending = append(pending, r.order)
			case dateSettled:
				run.Settled++
			case dateUndated:
				run.Undated++
			case dateMissing:
				run.Failed++
				note(names[r.id] + ": no longer in the vault")
			case dateFailed:
				run.Failed++
				note(names[r.id] + ": " + r.err.Error())
			}
		}
		if sinceWrite >= flush {
			if err := write(); err != nil {
				return run, err
			}
		}
		report()
	}
	if err := write(); err != nil {
		return run, err
	}
	run.Current = ""
	return run, nil
}
