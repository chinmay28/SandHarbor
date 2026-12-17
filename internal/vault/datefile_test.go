package vault

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// fileByDate runs a filing to its end and fails the test if it could not.
func fileByDate(t *testing.T, v *Vault, dir string, opts DateFileOptions) DateFiling {
	t.Helper()

	run, err := v.FileByDate(context.Background(), MainScope, dir, opts, nil)
	if err != nil {
		t.Fatalf("FileByDate %s: %v", dir, err)
	}
	return run
}

// The whole of it: the plan DateSort makes is the plan that is carried out.
func TestFileByDateCarriesOutThePlan(t *testing.T) {
	v := dated(t, "/photos", map[string]time.Time{
		"one.jpg":   at("2026-01-14T09:00:00Z"),
		"two.jpg":   at("2026-01-30T09:00:00Z"),
		"three.jpg": at("2025-07-04T09:00:00Z"),
	})

	run := fileByDate(t, v, "/photos", DateFileOptions{})

	if run.Files != 3 || run.Done != 3 || run.Filed != 3 || run.Unfiled != 0 {
		t.Errorf("run = %+v, want 3 of 3 filed", run)
	}
	// 2025, 2025/July, 2026 and 2026/January are four folders in the index,
	// but two the plan names: the parents come with them.
	if run.Folders != 2 {
		t.Errorf("made %d folders, want the 2 the plan names", run.Folders)
	}
	if run.Stopped || run.Current != "" || len(run.Notes) != 0 {
		t.Errorf("a clean run ended as %+v", run)
	}

	filed := filedAt(t, v)
	for _, want := range []string{
		"/photos/2026/January/one.jpg",
		"/photos/2026/January/two.jpg",
		"/photos/2025/July/three.jpg",
	} {
		if !filed[want] {
			t.Errorf("%s is not there after the run", want)
		}
	}
}

// What makes a stopped run safe to finish by asking again: filing twice does
// nothing the second time.
func TestFileByDateIsIdempotent(t *testing.T) {
	v := dated(t, "/photos", map[string]time.Time{
		"one.jpg": at("2026-01-14T09:00:00Z"),
		"two.jpg": at("2025-07-04T09:00:00Z"),
	})

	fileByDate(t, v, "/photos", DateFileOptions{DateSortOptions: DateSortOptions{Deep: true}})
	before := filedAt(t, v)

	again := fileByDate(t, v, "/photos", DateFileOptions{DateSortOptions: DateSortOptions{Deep: true}})
	if again.Files != 0 || again.Done != 0 || again.Folders != 0 {
		t.Errorf("the second run = %+v, want nothing to do", again)
	}
	after := filedAt(t, v)
	if len(after) != len(before) {
		t.Fatalf("the second run changed the tree: %v then %v", before, after)
	}
	for at := range before {
		if !after[at] {
			t.Errorf("%s moved on the second run", at)
		}
	}
}

// Filing everything under a folder empties the folders the files came from,
// and clearing up takes those — and only when asked.
func TestFileByDateRemovesWhatItEmptiesWhenAsked(t *testing.T) {
	build := func(t *testing.T) *Vault {
		v, _ := newTestVault(t, 3)
		fileDated(t, v, "/photos/phone/roll", "one.jpg", at("2026-01-14T09:00:00Z"))
		fileDated(t, v, "/photos/camera", "two.jpg", at("2026-01-30T09:00:00Z"))
		return v
	}
	deep := DateSortOptions{Deep: true}

	t.Run("asked", func(t *testing.T) {
		v := build(t)
		run := fileByDate(t, v, "/photos", DateFileOptions{DateSortOptions: deep, Prune: true})

		// /photos/phone/roll, /photos/phone and /photos/camera.
		if run.Removed != 3 || run.Kept != 0 {
			t.Errorf("removed %d and kept %d, want all 3 gone: %+v", run.Removed, run.Kept, run)
		}
		for _, gone := range []string{"/photos/phone/roll", "/photos/phone", "/photos/camera"} {
			if folderThere(t, v, gone) {
				t.Errorf("%s is still there", gone)
			}
		}
		if !folderThere(t, v, "/photos/2026/January") {
			t.Error("the folder filed into went with the ones filed out of")
		}
	})

	t.Run("not asked", func(t *testing.T) {
		v := build(t)
		run := fileByDate(t, v, "/photos", DateFileOptions{DateSortOptions: deep})

		if run.Removed != 0 {
			t.Errorf("removed %d folders nobody asked it to", run.Removed)
		}
		if !folderThere(t, v, "/photos/phone/roll") {
			t.Error("/photos/phone/roll was removed without being asked")
		}
	})
}

// The run says where it is as it goes: the count only ever rises, it is taken
// a batch at a time, and the last word is the whole plan.
func TestFileByDateReportsEachBatch(t *testing.T) {
	v := manyDated(t, "/photos", 7)

	var seen []DateFiling
	run, err := v.FileByDate(context.Background(), MainScope, "/photos",
		DateFileOptions{batch: 3}, func(at DateFiling) { seen = append(seen, at) })
	if err != nil {
		t.Fatalf("FileByDate: %v", err)
	}
	if run.Done != 7 || run.Filed != 7 {
		t.Fatalf("run = %+v, want 7 of 7", run)
	}

	if len(seen) == 0 || seen[0].Files != 7 || seen[0].Done != 0 {
		t.Fatalf("the first report = %+v, want the plan's size before anything is done", seen)
	}
	var counts []int
	for i, at := range seen {
		if i > 0 && at.Done < seen[i-1].Done {
			t.Errorf("the count went backwards: %d then %d", seen[i-1].Done, at.Done)
		}
		if len(counts) == 0 || counts[len(counts)-1] != at.Done {
			counts = append(counts, at.Done)
		}
	}
	if got, want := fmt.Sprint(counts), "[0 3 6 7]"; got != want {
		t.Errorf("the count went %s, want %s — a batch at a time", got, want)
	}
	// While it is moving, it names the folder it is filing into.
	named := false
	for _, at := range seen {
		if at.Current == "2026/January" {
			named = true
		}
	}
	if !named {
		t.Errorf("no report named the folder being filed into: %+v", seen)
	}
}

// A stop is not a failure: the batch in hand lands, the rest is left exactly
// where it was, and asking again finishes it.
func TestFileByDateStopsBetweenBatches(t *testing.T) {
	v := manyDated(t, "/photos", 7)

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	run, err := v.FileByDate(ctx, MainScope, "/photos", DateFileOptions{batch: 3}, func(at DateFiling) {
		// Pressed while the first batch is in hand.
		if at.Current != "" && at.Done == 0 {
			stop()
		}
	})
	if err != nil {
		t.Fatalf("a stopped run is an error: %v", err)
	}
	if !run.Stopped {
		t.Errorf("run = %+v, want it marked as stopped", run)
	}
	if run.Done != 3 || run.Filed != 3 {
		t.Errorf("stopped at %d filed of %d done, want the batch in hand and no more", run.Filed, run.Done)
	}

	loose := 0
	for where := range filedAt(t, v) {
		if !strings.HasPrefix(where, "/photos/2026/") {
			loose++
		}
	}
	if loose != 4 {
		t.Errorf("%d files are still loose, want the 4 the run did not reach", loose)
	}

	rest := fileByDate(t, v, "/photos", DateFileOptions{})
	if rest.Files != 4 || rest.Filed != 4 {
		t.Errorf("asking again = %+v, want exactly the 4 left", rest)
	}
}

// One row the vault will not apply is counted and named, and the rows around
// it go ahead — the plan was made a moment ago, and a moment is long enough
// for somebody to have put a file where one was going.
func TestFileByDateCountsWhatItCouldNotFile(t *testing.T) {
	v := dated(t, "/photos", map[string]time.Time{
		"one.jpg": at("2026-01-14T09:00:00Z"),
		"two.jpg": at("2026-01-30T09:00:00Z"),
	})

	squatted := false
	run, err := v.FileByDate(context.Background(), MainScope, "/photos", DateFileOptions{Prune: true},
		func(at DateFiling) {
			// After the folders are made and before anything is moved.
			if squatted || at.Folders == 0 {
				return
			}
			squatted = true
			fileDated(t, v, "/photos/2026/January", "one.jpg", at2026)
		})
	if err != nil {
		t.Fatalf("FileByDate: %v", err)
	}

	if run.Done != 2 || run.Filed != 1 || run.Unfiled != 1 {
		t.Errorf("run = %+v, want one filed and one not", run)
	}
	if len(run.Notes) != 1 || !strings.Contains(run.Notes[0], "one.jpg") {
		t.Errorf("notes = %q, want one line naming the file that stayed", run.Notes)
	}
	filed := filedAt(t, v)
	if !filed["/photos/one.jpg"] {
		t.Error("the file that could not be filed is not where it was")
	}
	if !filed["/photos/2026/January/two.jpg"] {
		t.Error("the file beside the refused one was not filed")
	}
}

// A vault locked under a run ends it with what it had done and why, rather
// than with a plan's worth of files reported as gone.
func TestFileByDateEndsWhenTheVaultIsLockedUnderIt(t *testing.T) {
	v := manyDated(t, "/photos", 7)

	locked := false
	run, err := v.FileByDate(context.Background(), MainScope, "/photos", DateFileOptions{batch: 3},
		func(at DateFiling) {
			if !locked && at.Done == 3 {
				locked = true
				v.Lock()
			}
		})

	if !errors.Is(err, ErrLocked) {
		t.Fatalf("a run on a vault locked under it ended with %v, want ErrLocked", err)
	}
	if run.Done != 3 || run.Filed != 3 || run.Unfiled != 0 {
		t.Errorf("run = %+v, want the one batch it filed and nothing counted as missing", run)
	}
}

// A run that cannot start says so, and has changed nothing.
func TestFileByDateRefusesWhatItCannotPlan(t *testing.T) {
	v := dated(t, "/photos", map[string]time.Time{"one.jpg": at("2026-01-14T09:00:00Z")})
	ctx := context.Background()

	if _, err := v.FileByDate(ctx, MainScope, "/nowhere", DateFileOptions{}, nil); err == nil {
		t.Error("a folder that is not there was filed")
	}
	bad := DateFileOptions{DateSortOptions: DateSortOptions{Grain: "week"}}
	if _, err := v.FileByDate(ctx, MainScope, "/photos", bad, nil); err == nil {
		t.Error("a grain nobody knows was filed by")
	}
	if !filedAt(t, v)["/photos/one.jpg"] {
		t.Error("a run that could not start moved something")
	}
}

// A picture follows its file through a run, as it does through one move.
func TestFileByDateCarriesTheThumbnails(t *testing.T) {
	v, _ := newTestVault(t, 3)
	one := fileDated(t, v, "/photos", "one.jpg", at("2026-01-14T09:00:00Z"))
	want := storeThumb(t, v, one.ID, "picture-of-one")

	fileByDate(t, v, "/photos", DateFileOptions{})

	got, err := v.Thumb(context.Background(), one.ID)
	if err != nil {
		t.Fatalf("Thumb after the run: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("thumbnail = %q, want %q", got, want)
	}
}

// The cost that made filing a camera roll take hours: a folder's pack is one
// stored object, and carrying pictures a batch at a time wrote the folder
// being filed out of once per batch. A run of many batches writes each pack
// once, whatever the batch size.
func TestFileByDateWritesEachPackOnceHoweverManyBatches(t *testing.T) {
	v, counts := countingVault(t)
	for i := range 6 {
		e := fileDated(t, v, "/photos", fmt.Sprintf("img-%d.jpg", i), at2026.Add(time.Duration(i)*time.Hour))
		storeThumb(t, v, e.ID, fmt.Sprintf("picture-%d", i))
	}

	counts.reset()
	run, err := v.FileByDate(context.Background(), MainScope, "/photos", DateFileOptions{batch: 2}, nil)
	if err != nil {
		t.Fatalf("FileByDate: %v", err)
	}
	if run.Filed != 6 {
		t.Fatalf("run = %+v, want all 6 filed", run)
	}

	// The folder gaining the pictures and the folder losing them, three parts
	// each — where a pack carried per batch was three batches of both.
	if stored := counts.puts(); stored > 2*3 || stored == 0 {
		t.Errorf("filing in 3 batches stored %d parts, want one pack per folder: at most %d", stored, 2*3)
	}
	if got := len(v.ThumbIDs(MainScope, "/photos/2026/January")); got != 6 {
		t.Errorf("the folder filed into holds %d thumbnails, want all 6", got)
	}
	if got := v.ThumbIDs(MainScope, "/photos"); len(got) != 0 {
		t.Errorf("the folder filed out of still holds thumbnails %v", got)
	}
}

// A stopped run still carries the pictures of what it moved: a file filed is
// a file whose picture is where it is.
func TestFileByDateCarriesThePicturesOfAStoppedRun(t *testing.T) {
	v, _ := newTestVault(t, 3)
	var ids []string
	for i := range 4 {
		e := fileDated(t, v, "/photos", fmt.Sprintf("img-%d.jpg", i), at2026.Add(time.Duration(i)*time.Hour))
		storeThumb(t, v, e.ID, fmt.Sprintf("picture-%d", i))
		ids = append(ids, e.ID)
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	run, err := v.FileByDate(ctx, MainScope, "/photos", DateFileOptions{batch: 2}, func(at DateFiling) {
		if at.Done == 2 {
			stop()
		}
	})
	if err != nil || !run.Stopped || run.Filed != 2 {
		t.Fatalf("run = %+v, %v; want stopped after the first batch", run, err)
	}
	if got := len(v.ThumbIDs(MainScope, "/photos/2026/January")); got != 2 {
		t.Errorf("the folder filed into holds %d thumbnails, want the 2 that moved", got)
	}
	if got := len(v.ThumbIDs(MainScope, "/photos")); got != 2 {
		t.Errorf("the folder filed out of holds %d thumbnails, want the 2 that stayed", got)
	}
}

// However large the plan, a run writes the index a bounded number of times:
// the index is written whole each time, so a fixed batch made the cost grow
// with the square of the vault.
func TestDateFileBatchBoundsTheIndexWrites(t *testing.T) {
	for _, moves := range []int{1, 499, 500, 9_999, 10_001, 108_536, 1_000_000} {
		batch := dateFileBatchFor(moves)
		if batch < dateFileBatch {
			t.Errorf("%d moves go %d to a write, want at least %d", moves, batch, dateFileBatch)
		}
		if writes := (moves + batch - 1) / batch; writes > dateFileWrites {
			t.Errorf("%d moves take %d writes, want at most %d", moves, writes, dateFileWrites)
		}
	}
}

var at2026 = at("2026-01-02T09:00:00Z")

// manyDated is a folder of n files, all dated January 2026, so a filing of it
// is n moves into one folder.
func manyDated(t *testing.T, dir string, n int) *Vault {
	t.Helper()

	files := map[string]time.Time{}
	for i := range n {
		files[fmt.Sprintf("img-%02d.jpg", i)] = at2026.Add(time.Duration(i) * time.Hour)
	}
	return dated(t, dir, files)
}

// folderThere reports whether the index has the folder.
func folderThere(t *testing.T, v *Vault, dir string) bool {
	t.Helper()

	v.mu.RLock()
	defer v.mu.RUnlock()
	m, err := v.manifestForLocked(MainScope)
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	return m.FolderExists(dir)
}
