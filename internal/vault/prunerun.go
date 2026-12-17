package vault

import (
	"context"
	"sort"
)

// Removing the empty folders under one, carried out here rather than by
// whoever asked — the third of the organizer's tree-wide runs, beside filing
// by date and flattening, and carried out by the same code (carryOut in
// organizerun.go) as the pass those two end with.
//
// It was a request per folder from the page, and each one a whole-index
// write. A tree a phone's camera folders left behind is a few hundred empty
// folders, and at a hundred thousand files that is a few hundred writes of a
// 150 MB index while a dialog is held open. Here it is one.

// RunPrune removes every folder strictly below dir that holds no file at any
// depth, and says how it went. dir itself is never removed: it is the folder
// being tidied, not one of the things a tidy takes away.
//
// The folders are found as the run starts — the tree as it is then, not as a
// page saw it a while ago — and go deepest first in one index write, each
// non-recursively, so one that has come to hold something since is kept and
// named rather than emptied. The report's Files is zero: nothing moves.
//
// onProgress is called as the run goes (see carryOut); it may be nil. ctx done
// before the write is a stop, with nothing removed; once the write has begun
// it is finished. An error means there is no such folder or the vault as a
// whole failed, and then no folder has gone.
func (v *Vault) RunPrune(ctx context.Context, scope Scope, dir string, onProgress func(OrganizeRun)) (OrganizeRun, error) {
	survey, err := v.Survey(scope, dir)
	if err != nil {
		return OrganizeRun{}, err
	}
	return v.carryOut(ctx, scope, organizePlan{path: survey.Path, emptied: emptyFolders(survey)}, true, 0, onProgress)
}

// emptyFolders is every folder in a survey that holds no file at any depth,
// children before parents: removal is non-recursive, so a parent whose only
// contents are empty folders can go only after they have.
func emptyFolders(s *Survey) []string {
	var empty []SurveyFolder
	for _, f := range s.Folders {
		if f.Total == 0 {
			empty = append(empty, f)
		}
	}
	sort.SliceStable(empty, func(i, j int) bool {
		if empty[i].Depth != empty[j].Depth {
			return empty[i].Depth > empty[j].Depth
		}
		return empty[i].Path > empty[j].Path
	})
	out := make([]string, len(empty))
	for i, f := range empty {
		out[i] = f.Path
	}
	return out
}
