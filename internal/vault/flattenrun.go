package vault

import "context"

// Flattening a folder, carried out here rather than by whoever asked: the plan
// is Flatten's (flatten.go), and carrying it out is carryOut's
// (organizerun.go), which says why both halves are shaped as they are.

// FlattenRunOptions is how far to flatten and what to call what moves, and
// whether to clear up afterwards.
type FlattenRunOptions struct {
	FlattenOptions

	// Prune removes the folders the moves leave holding nothing, deepest
	// first — FlattenPlan.Emptied, in one write (RemoveEmptyFolders). With no
	// file to move it is the whole run: a tree already flat but for the empty
	// folders left in it.
	Prune bool

	// batch is how many moves go to one index write; zero is
	// organizeBatchFor. Here for tests.
	batch int
}

// FlattenRun is where a flatten has got to, and, once it is done, what it came
// to: what carrying out the plan did, and what the plan was asked.
type FlattenRun struct {
	OrganizeRun
	Keep   int    `json:"keep"`
	From   string `json:"from"`
	Merge  bool   `json:"merge"`
	Prefix bool   `json:"prefix"`
}

// RunFlatten flattens dir — plans it with Flatten and carries the plan out —
// and says how it went. onProgress is called as the run goes (see carryOut);
// it may be nil.
//
// ctx done is a stop, not a failure: the run returns what it did with Stopped
// set. An error means the run could not start (no such folder, options the
// plan refuses) or the vault as a whole failed part-way, and then the
// FlattenRun returned beside it is still what was done before it did.
func (v *Vault) RunFlatten(ctx context.Context, scope Scope, dir string, opts FlattenRunOptions, onProgress func(FlattenRun)) (FlattenRun, error) {
	plan, err := v.Flatten(scope, dir, opts.FlattenOptions)
	if err != nil {
		return FlattenRun{}, err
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

	as := func(run OrganizeRun) FlattenRun {
		return FlattenRun{OrganizeRun: run, Keep: plan.Keep, From: plan.From, Merge: plan.Merge, Prefix: plan.Prefix}
	}
	var progress func(OrganizeRun)
	if onProgress != nil {
		progress = func(at OrganizeRun) { onProgress(as(at)) }
	}
	run, err := v.carryOut(ctx, scope, steps, opts.Prune, opts.batch, progress)
	return as(run), err
}
