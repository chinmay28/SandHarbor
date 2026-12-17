package vault

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// runFlatten runs a flatten to its end and fails the test if it could not.
func runFlatten(t *testing.T, v *Vault, dir string, opts FlattenRunOptions) FlattenRun {
	t.Helper()

	run, err := v.RunFlatten(context.Background(), MainScope, dir, opts, nil)
	if err != nil {
		t.Fatalf("RunFlatten %s: %v", dir, err)
	}
	return run
}

// filmTree is a small library two and three folders deep.
func filmTree(t *testing.T) *Vault {
	t.Helper()
	v, _ := newTestVault(t, 3)
	when := at("2024-03-02T10:00:00Z")
	fileDated(t, v, "/m", "loose.mkv", when)
	fileDated(t, v, "/m/action/matrix", "matrix.mkv", when)
	fileDated(t, v, "/m/action/matrix/subs", "en.srt", when)
	fileDated(t, v, "/m/drama/heat", "heat.mkv", when)
	return v
}

// The whole of it: the plan Flatten makes is the plan that is carried out, and
// the folders it empties go when asked.
func TestRunFlattenCarriesOutThePlan(t *testing.T) {
	v := filmTree(t)

	run := runFlatten(t, v, "/m", FlattenRunOptions{Prune: true})

	if run.Files != 3 || run.Done != 3 || run.Moved != 3 || run.Unmoved != 0 {
		t.Errorf("run = %+v, want 3 of 3 moved", run)
	}
	if run.Folders != 0 {
		t.Errorf("a flatten all the way made %d folders", run.Folders)
	}
	// action/matrix/subs, action/matrix, action, drama/heat, drama.
	if run.Removed != 5 || run.Kept != 0 {
		t.Errorf("removed %d and kept %d, want all 5 emptied folders gone", run.Removed, run.Kept)
	}
	if run.Stopped || run.Current != "" {
		t.Errorf("a clean run ended as %+v", run)
	}

	filed := filedAt(t, v)
	for _, want := range []string{"/m/loose.mkv", "/m/matrix.mkv", "/m/en.srt", "/m/heat.mkv"} {
		if !filed[want] {
			t.Errorf("%s is not there after the flatten", want)
		}
	}
	for _, gone := range []string{"/m/action", "/m/drama"} {
		if folderThere(t, v, gone) {
			t.Errorf("%s is still there", gone)
		}
	}
}

// The plan's options reach the plan: one level kept nearest the files, the
// folder that brings into being made first, and the report says what it was
// asked.
func TestRunFlattenTakesThePlansOptions(t *testing.T) {
	v := filmTree(t)

	run := runFlatten(t, v, "/m", FlattenRunOptions{
		FlattenOptions: FlattenOptions{Keep: 1, From: FromLeaf},
	})

	if run.Keep != 1 || run.From != string(FromLeaf) {
		t.Errorf("the report does not say what was asked: %+v", run)
	}
	filed := filedAt(t, v)
	for _, want := range []string{"/m/matrix/matrix.mkv", "/m/subs/en.srt", "/m/heat/heat.mkv"} {
		if !filed[want] {
			t.Errorf("%s is not there: %v", want, filed)
		}
	}
	if run.Folders == 0 {
		t.Error("the folders the files kept were not counted as made")
	}
	// Not asked to clear up, so the folders the files left are still there.
	if !folderThere(t, v, "/m/action") {
		t.Error("/m/action went without being asked")
	}
}

// A tree already flat but for its empty folders is a run with nothing to move
// and only the clearing up to do — which is what the dialog offers it.
func TestRunFlattenWithNothingToMoveStillClearsUp(t *testing.T) {
	v, _ := newTestVault(t, 3)
	fileDated(t, v, "/m", "loose.mkv", at("2024-03-02T10:00:00Z"))
	mkdirs(t, v, "/m/old/empty", "/m/older")

	run := runFlatten(t, v, "/m", FlattenRunOptions{Prune: true})

	if run.Files != 0 || run.Removed != 3 {
		t.Errorf("run = %+v, want nothing moved and 3 folders removed", run)
	}
	if folderThere(t, v, "/m/old") || folderThere(t, v, "/m/older") {
		t.Error("the empty folders are still there")
	}
}

// Flattening twice does nothing the second time, which is what makes a
// stopped run safe to finish by pressing it again.
func TestRunFlattenIsIdempotent(t *testing.T) {
	v := filmTree(t)
	runFlatten(t, v, "/m", FlattenRunOptions{Prune: true})

	again := runFlatten(t, v, "/m", FlattenRunOptions{Prune: true})
	if again.Files != 0 || again.Moved != 0 || again.Removed != 0 {
		t.Errorf("the second run = %+v, want nothing to do", again)
	}
}

// A run of many batches out of a folder writes each pack once: the cost that
// made flattening a camera roll take hours.
func TestRunFlattenWritesEachPackOnceHoweverManyBatches(t *testing.T) {
	v, counts := countingVault(t)
	for i := range 6 {
		e := fileDated(t, v, "/photos/2013/June", fmt.Sprintf("img-%d.jpg", i), at2026.Add(time.Duration(i)*time.Hour))
		storeThumb(t, v, e.ID, fmt.Sprintf("picture-%d", i))
	}

	counts.reset()
	run, err := v.RunFlatten(context.Background(), MainScope, "/photos", FlattenRunOptions{batch: 2}, nil)
	if err != nil || run.Moved != 6 {
		t.Fatalf("run = %+v, %v; want all 6 moved", run, err)
	}
	if stored := counts.puts(); stored > 2*3 || stored == 0 {
		t.Errorf("flattening in 3 batches stored %d parts, want one pack per folder: at most %d", stored, 2*3)
	}
	if got := len(v.ThumbIDs(MainScope, "/photos")); got != 6 {
		t.Errorf("the flattened folder holds %d thumbnails, want all 6", got)
	}
}

// A run that cannot start says so, and has changed nothing.
func TestRunFlattenRefusesWhatItCannotPlan(t *testing.T) {
	v := filmTree(t)
	ctx := context.Background()

	if _, err := v.RunFlatten(ctx, MainScope, "/nowhere", FlattenRunOptions{}, nil); err == nil {
		t.Error("a folder that is not there was flattened")
	}
	bad := FlattenRunOptions{FlattenOptions: FlattenOptions{Keep: -1}}
	if _, err := v.RunFlatten(ctx, MainScope, "/m", bad, nil); err == nil {
		t.Error("a negative number of levels was kept")
	}
	if !filedAt(t, v)["/m/action/matrix/matrix.mkv"] {
		t.Error("a run that could not start moved something")
	}
}
