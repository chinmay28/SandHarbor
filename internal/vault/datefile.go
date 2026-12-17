package vault

import "context"

// Filing a folder by date, carried out here rather than by whoever asked: the
// plan is DateSort's (datesort.go), and carrying it out is carryOut's
// (organizerun.go), which says why both halves are shaped as they are.

// DateFileOptions is what to file and how finely, and whether to clear up
// afterwards.
type DateFileOptions struct {
	DateSortOptions

	// Prune removes the folders the moves leave holding nothing, deepest
	// first — DatePlan.Emptied, in one write (RemoveEmptyFolders). One that
	// turns out to still hold something is kept rather than taken.
	Prune bool

	// batch is how many moves go to one index write; zero is
	// organizeBatchFor. Here for tests, which want a run of several batches
	// without storing thousands of files to get one.
	batch int
}

// DateFiling is where a filing has got to, and, once it is done, what it came
// to: what carrying out the plan did, and what the plan was asked.
type DateFiling struct {
	OrganizeRun
	Grain string `json:"grain"`
	Deep  bool   `json:"deep"`
}

// FileByDate files dir by the date each file was last modified — plans it with
// DateSort and carries the plan out — and says how it went. onProgress is
// called as the run goes (see carryOut); it may be nil.
//
// ctx done is a stop, not a failure: the run returns what it did with Stopped
// set. An error means the run could not start (no such folder, a grain it does
// not know) or the vault as a whole failed part-way, and then the DateFiling
// returned beside it is still what was done before it did.
func (v *Vault) FileByDate(ctx context.Context, scope Scope, dir string, opts DateFileOptions, onProgress func(DateFiling)) (DateFiling, error) {
	plan, err := v.DateSort(scope, dir, opts.DateSortOptions)
	if err != nil {
		return DateFiling{}, err
	}

	steps := organizePlan{path: plan.Path, emptied: plan.Emptied, was: make(map[string]string, len(plan.Moves))}
	for _, f := range plan.Folders {
		if !f.Exists {
			steps.folders = append(steps.folders, f.Path)
		}
	}
	steps.moves = make([]MoveOrder, len(plan.Moves))
	for i, m := range plan.Moves {
		steps.moves[i] = MoveOrder{ID: m.ID, Dir: m.To, Name: m.As}
		steps.was[m.ID] = JoinPath(m.Dir, m.Name)
	}

	as := func(run OrganizeRun) DateFiling {
		return DateFiling{OrganizeRun: run, Grain: plan.Grain, Deep: plan.Deep}
	}
	var progress func(OrganizeRun)
	if onProgress != nil {
		progress = func(at OrganizeRun) { onProgress(as(at)) }
	}
	run, err := v.carryOut(ctx, scope, steps, opts.Prune, opts.batch, progress)
	return as(run), err
}
