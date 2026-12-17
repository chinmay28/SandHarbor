package vault

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

var (
	timeUploaded = at("2026-03-01T15:00:00Z")
	timeMade     = at("2022-08-09T18:30:00Z")
)

// anArrivedRoll is a folder dated the day it arrived: one photo whose name
// states its date, two clips whose date is inside, one already right, one
// carrying none, and a document with nothing to say.
func anArrivedRoll(t *testing.T) (*Vault, map[string]*Entry) {
	t.Helper()
	v, _ := newTestVault(t, 3)
	files := map[string]*Entry{
		"named":  kept(t, v, "/roll", "IMG_20230514_101502.jpg", []byte("photo"), timeUploaded),
		"clip":   kept(t, v, "/roll", "holiday.mp4", clipMade(timeMade), timeUploaded),
		"deeper": kept(t, v, "/roll/later", "party.mp4", clipMade(timeMade), timeUploaded),
		"right":  kept(t, v, "/roll", "beach.mp4", clipMade(timeMade), timeMade.Add(time.Hour)),
		"blank":  kept(t, v, "/roll", "screen.mp4", []byte("not a movie"), timeUploaded),
		"text":   kept(t, v, "/roll", "notes.txt", []byte("words"), timeUploaded),
	}
	return v, files
}

func runTimeFix(t *testing.T, v *Vault, dir string, opts TimeFixRunOptions) TimeFixRun {
	t.Helper()
	run, err := v.RunTimeFix(context.Background(), MainScope, dir, opts, nil)
	if err != nil {
		t.Fatalf("RunTimeFix %s: %v", dir, err)
	}
	return run
}

// The whole of it: the names set, the files opened, and each counted once.
func TestRunTimeFixCarriesOutThePlan(t *testing.T) {
	v, files := anArrivedRoll(t)

	run := runTimeFix(t, v, "/roll", TimeFixRunOptions{
		TimeFixOptions: TimeFixOptions{Deep: true}, Read: true,
	})

	want := TimeFixRun{
		Path: "/roll", Deep: true, Read: true,
		Files: 5, Done: 5, Named: 1,
		Fixed: 3, Settled: 1, Undated: 1,
	}
	if !runsEqual(run, want) {
		t.Errorf("run = %+v, want %+v", run, want)
	}
	if got := files["named"].ModifiedAt; !got.Equal(at("2023-05-14T10:15:02Z")) {
		t.Errorf("the named photo says %s", got)
	}
	for _, key := range []string{"clip", "deeper"} {
		if got := files[key].ModifiedAt; !got.Equal(timeMade) {
			t.Errorf("%s says %s, want %s", key, got, timeMade)
		}
	}
	for _, key := range []string{"blank", "text"} {
		if got := files[key].ModifiedAt; !got.Equal(timeUploaded) {
			t.Errorf("%s carries no date and was moved to %s", key, got)
		}
	}
}

// Without reading, only names are acted on and no file is opened.
func TestRunTimeFixWithoutReadingSetsOnlyNames(t *testing.T) {
	v, files := anArrivedRoll(t)

	run := runTimeFix(t, v, "/roll", TimeFixRunOptions{})

	if run.Files != 1 || run.Fixed != 1 || run.Read {
		t.Errorf("run = %+v, want the one name set", run)
	}
	if got := files["clip"].ModifiedAt; !got.Equal(timeUploaded) {
		t.Errorf("a clip was corrected without being asked to be read: %s", got)
	}
}

// Pressing it twice does nothing the second time: what was put right agrees
// with itself.
func TestRunTimeFixIsIdempotent(t *testing.T) {
	v, _ := anArrivedRoll(t)
	opts := TimeFixRunOptions{TimeFixOptions: TimeFixOptions{Deep: true}, Read: true}
	runTimeFix(t, v, "/roll", opts)

	again := runTimeFix(t, v, "/roll", opts)

	if again.Fixed != 0 || again.Named != 0 || again.Failed != 0 {
		t.Errorf("the second run = %+v, want nothing fixed", again)
	}
}

// What is read is written at most every flush reads, not after each handful:
// a write is the whole index. With one file to a report and two to a write,
// the corrections land in twos.
func TestRunTimeFixWritesWhatItReadsInBatches(t *testing.T) {
	v, _ := newTestVault(t, 3)
	for i := range 5 {
		kept(t, v, "/clips", fmt.Sprintf("clip-%d.mp4", i), clipMade(timeMade), timeUploaded)
	}

	var done, fixed []int
	_, err := v.RunTimeFix(context.Background(), MainScope, "/clips",
		TimeFixRunOptions{Read: true, chunk: 1, flush: 2},
		func(at TimeFixRun) {
			// The report after each file, not the one before the next.
			if at.Done == 0 || (len(done) > 0 && done[len(done)-1] == at.Done) {
				return
			}
			done = append(done, at.Done)
			fixed = append(fixed, at.Fixed)
		})
	if err != nil {
		t.Fatalf("RunTimeFix: %v", err)
	}

	if want := []int{1, 2, 3, 4, 5}; !slices.Equal(done, want) {
		t.Errorf("done went %v, want %v", done, want)
	}
	if want := []int{0, 2, 2, 4, 4}; !slices.Equal(fixed, want) {
		t.Errorf("fixed went %v, want %v: written every two reads", fixed, want)
	}
}

// The writes stay few however many files are opened.
func TestTimeFlushBoundsTheIndexWrites(t *testing.T) {
	for _, reads := range []int{1, 499, 500, 10_000, 108_536} {
		flush := timeFlushFor(reads)
		if writes := (reads + flush - 1) / flush; writes > organizeWrites {
			t.Errorf("%d reads: %d writes, want at most %d", reads, writes, organizeWrites)
		}
	}
}

// Stopped between handfuls, a run writes what it read and says so; fixing
// again finishes the rest.
func TestRunTimeFixStopsAndKeepsWhatItRead(t *testing.T) {
	v, _ := newTestVault(t, 3)
	for i := range 4 {
		kept(t, v, "/clips", fmt.Sprintf("clip-%d.mp4", i), clipMade(timeMade), timeUploaded)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	run, err := v.RunTimeFix(ctx, MainScope, "/clips",
		TimeFixRunOptions{Read: true, chunk: 1, flush: 100},
		func(at TimeFixRun) {
			if at.Done == 2 {
				cancel()
			}
		})
	if err != nil {
		t.Fatalf("RunTimeFix: %v", err)
	}
	if !run.Stopped || run.Done != 2 || run.Fixed != 2 {
		t.Errorf("run = %+v, want stopped with the 2 read written", run)
	}

	rest := runTimeFix(t, v, "/clips", TimeFixRunOptions{Read: true})
	if rest.Files != 4 || rest.Fixed != 2 || rest.Settled != 2 {
		t.Errorf("fixing again = %+v, want the other 2 fixed and the first 2 settled", rest)
	}
}

// A file gone since the plan is counted and named, and the rest go ahead.
func TestRunTimeFixNamesAFileItCouldNotRead(t *testing.T) {
	v, files := anArrivedRoll(t)
	var deleted bool

	run, err := v.RunTimeFix(context.Background(), MainScope, "/roll", TimeFixRunOptions{Read: true, chunk: 1},
		func(at TimeFixRun) {
			if !deleted && at.Current == "" && at.Done == 1 {
				deleted = true
				if _, err := v.Delete(context.Background(), files["clip"].ID); err != nil {
					t.Fatalf("Delete: %v", err)
				}
			}
		})
	if err != nil {
		t.Fatalf("RunTimeFix: %v", err)
	}
	if run.Failed != 1 || len(run.Notes) != 1 || run.Notes[0] != "/roll/holiday.mp4: no longer in the vault" {
		t.Errorf("run = %+v, want the deleted clip named", run)
	}
	if run.Done != run.Files {
		t.Errorf("the run stopped at %d of %d", run.Done, run.Files)
	}
}

// A run that cannot start says so and changes nothing; a locked vault is an
// error, not a run of failures.
func TestRunTimeFixRefusesWhatItCannotPlan(t *testing.T) {
	v, files := anArrivedRoll(t)
	ctx := context.Background()

	if _, err := v.RunTimeFix(ctx, MainScope, "/nowhere", TimeFixRunOptions{}, nil); err == nil {
		t.Error("a folder that is not there was fixed")
	}
	bad := TimeFixRunOptions{TimeFixOptions: TimeFixOptions{Offset: 5000}}
	if _, err := v.RunTimeFix(ctx, MainScope, "/roll", bad, nil); err == nil {
		t.Error("an offset of days from UTC was taken")
	}
	if got := files["named"].ModifiedAt; !got.Equal(timeUploaded) {
		t.Errorf("a run that could not start changed a date: %s", got)
	}
	v.Lock()
	if _, err := v.RunTimeFix(ctx, MainScope, "/roll", TimeFixRunOptions{Read: true}, nil); err == nil {
		t.Error("a locked vault was fixed")
	}
}

func runsEqual(a, b TimeFixRun) bool {
	return reflect.DeepEqual(a, b)
}
