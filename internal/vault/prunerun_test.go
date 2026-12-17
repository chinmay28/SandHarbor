package vault

import (
	"context"
	"slices"
	"testing"
)

// prunedTree is a folder whose empty folders are a tree, beside one that
// holds a file three folders down.
func prunedTree(t *testing.T) *Vault {
	t.Helper()
	v, _ := newTestVault(t, 3)
	mkdirs(t, v, "/phone/DCIM/2013/June", "/phone/DCIM/2013/July", "/phone/empty", "/elsewhere/empty")
	fileDated(t, v, "/phone/keep/deep/down", "kept.jpg", at2026)
	return v
}

// The whole of it: every folder holding nothing at any depth goes, children
// before parents, and nothing that holds a file — nor the folder asked about,
// nor anything outside it.
func TestRunPruneRemovesEveryEmptyFolderBelow(t *testing.T) {
	v := prunedTree(t)

	run, err := v.RunPrune(context.Background(), MainScope, "/phone", nil)
	if err != nil {
		t.Fatalf("RunPrune: %v", err)
	}

	// DCIM/2013/June, DCIM/2013/July, DCIM/2013, DCIM, empty.
	if run.Removed != 5 || run.Kept != 0 {
		t.Errorf("run = %+v, want 5 removed and none kept", run)
	}
	if run.Files != 0 || run.Moved != 0 || run.Folders != 0 {
		t.Errorf("removing empty folders moved or made something: %+v", run)
	}
	if run.Path != "/phone" || run.Stopped || run.Current != "" {
		t.Errorf("a clean run ended as %+v", run)
	}
	for _, gone := range []string{"/phone/DCIM", "/phone/DCIM/2013", "/phone/DCIM/2013/June", "/phone/empty"} {
		if folderThere(t, v, gone) {
			t.Errorf("%s is still there", gone)
		}
	}
	for _, stays := range []string{"/phone", "/phone/keep", "/phone/keep/deep/down", "/elsewhere/empty"} {
		if !folderThere(t, v, stays) {
			t.Errorf("%s went, and should not have", stays)
		}
	}
	if !filedAt(t, v)["/phone/keep/deep/down/kept.jpg"] {
		t.Error("the file under the folders kept is gone")
	}
}

// Children before parents, or a parent whose only contents are empty folders
// could not go at all.
func TestEmptyFoldersAreDeepestFirst(t *testing.T) {
	v := prunedTree(t)
	survey, err := v.Survey(MainScope, "/phone")
	if err != nil {
		t.Fatalf("Survey: %v", err)
	}

	got := emptyFolders(survey)

	want := []string{"/phone/DCIM/2013/June", "/phone/DCIM/2013/July", "/phone/DCIM/2013", "/phone/empty", "/phone/DCIM"}
	if !slices.Equal(got, want) {
		t.Errorf("emptyFolders = %v, want %v", got, want)
	}
}

// Pressing it twice does nothing the second time, and says so.
func TestRunPruneIsIdempotent(t *testing.T) {
	v := prunedTree(t)
	ctx := context.Background()
	if _, err := v.RunPrune(ctx, MainScope, "/phone", nil); err != nil {
		t.Fatalf("RunPrune: %v", err)
	}

	again, err := v.RunPrune(ctx, MainScope, "/phone", nil)
	if err != nil || again.Removed != 0 || again.Kept != 0 {
		t.Errorf("the second run = %+v, %v; want nothing to do", again, err)
	}
}

// The bar has something to say while the write is going.
func TestRunPruneReportsItsPass(t *testing.T) {
	v := prunedTree(t)
	var said []string

	_, err := v.RunPrune(context.Background(), MainScope, "/phone", func(at OrganizeRun) {
		said = append(said, at.Current)
	})
	if err != nil {
		t.Fatalf("RunPrune: %v", err)
	}
	if !slices.Contains(said, "clearing up the folders left empty") {
		t.Errorf("progress said %q, never what it was doing", said)
	}
}

// Stopped before its write, a run removes nothing and says it was stopped.
func TestRunPruneStoppedFirstRemovesNothing(t *testing.T) {
	v := prunedTree(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	run, err := v.RunPrune(ctx, MainScope, "/phone", nil)
	if err != nil {
		t.Fatalf("RunPrune: %v", err)
	}
	if !run.Stopped || run.Removed != 0 {
		t.Errorf("run = %+v, want stopped with nothing removed", run)
	}
	if !folderThere(t, v, "/phone/DCIM/2013/June") {
		t.Error("a stopped run removed a folder")
	}
}

// A folder that is not there, or a vault that is locked, is an error and
// removes nothing.
func TestRunPruneRefusesWhatItCannotRead(t *testing.T) {
	v := prunedTree(t)
	ctx := context.Background()

	if _, err := v.RunPrune(ctx, MainScope, "/nowhere", nil); err == nil {
		t.Error("a folder that is not there was tidied")
	}
	v.Lock()
	if _, err := v.RunPrune(ctx, MainScope, "/phone", nil); err == nil {
		t.Error("a locked vault was tidied")
	}
}
