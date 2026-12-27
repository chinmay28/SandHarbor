package vault

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func activityAt(what string, at time.Time) Activity {
	return Activity{Kind: "delete", What: what, Outcome: ActivityDone, StartedAt: at}
}

// Entries past the keeping time are dropped, and the ones inside it kept in
// the order they were written.
func TestKeptActivityDropsWhatHasAgedOut(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	kept := keptActivity([]Activity{
		activityAt("old", now.Add(-ActivityKeep-time.Minute)),
		activityAt("edge", now.Add(-ActivityKeep)),
		activityAt("new", now.Add(-time.Hour)),
	}, now)
	if len(kept) != 2 || kept[0].What != "edge" || kept[1].What != "new" {
		t.Fatalf("kept = %v", kept)
	}
}

func TestKeptActivityHoldsToItsCeiling(t *testing.T) {
	now := time.Now()
	entries := make([]Activity, maxActivityEntries+3)
	for i := range entries {
		entries[i] = activityAt(fmt.Sprint(i), now)
	}
	kept := keptActivity(entries, now)
	if len(kept) != maxActivityEntries || kept[0].What != "3" {
		t.Fatalf("kept %d starting at %q, want the newest %d", len(kept), kept[0].What, maxActivityEntries)
	}
}

// A page is newest first, cut where it was asked to be, and says how many
// entries there are in all.
func TestPageOfActivity(t *testing.T) {
	now := time.Now()
	var entries []Activity
	for i := 0; i < 5; i++ {
		entries = append(entries, activityAt(fmt.Sprint(i), now))
	}
	whats := func(p ActivityPage) string {
		s := ""
		for _, e := range p.Entries {
			s += e.What
		}
		return s
	}
	for _, c := range []struct {
		offset, limit int
		want          string
	}{
		{0, 2, "43"}, {2, 2, "21"}, {4, 2, "0"}, {5, 2, ""}, {9, 2, ""}, {-1, 2, "43"}, {0, 0, "43210"},
	} {
		page := pageOfActivity(entries, c.offset, c.limit)
		if got := whats(page); got != c.want || page.Total != 5 {
			t.Errorf("offset %d limit %d: %q of %d, want %q of 5", c.offset, c.limit, got, page.Total, c.want)
		}
	}
	if page := pageOfActivity(nil, 0, 10); page.Entries == nil || page.KeepDays != 30 {
		t.Errorf("an empty log: %+v", page)
	}
}

// What is recorded can be read back, newest first, survives a lock, is not
// readable while locked, and is sealed on disk.
func TestActivityIsRecordedSealedAndReadBack(t *testing.T) {
	v, _ := newTestVault(t, 3)

	notes := make([]string, maxActivityNotes+2)
	for i := range notes {
		notes[i] = fmt.Sprint("note ", i)
	}
	if err := v.RecordActivity(Activity{Kind: "delete", What: "/Photos/lake.jpg", Outcome: ActivityDone, Notes: notes}); err != nil {
		t.Fatalf("RecordActivity: %v", err)
	}
	if err := v.RecordActivity(activityAt("too old", time.Now().Add(-ActivityKeep-time.Hour))); err != nil {
		t.Fatalf("RecordActivity: %v", err)
	}
	if err := v.RecordActivity(Activity{Kind: "delete", What: "second", Outcome: ActivityStopped}); err != nil {
		t.Fatalf("RecordActivity: %v", err)
	}

	page, err := v.ActivityLog(0, 10)
	if err != nil {
		t.Fatalf("ActivityLog: %v", err)
	}
	if page.Total != 2 || page.Entries[0].What != "second" || page.Entries[1].What != "/Photos/lake.jpg" {
		t.Fatalf("page = %+v", page)
	}
	first := page.Entries[1]
	if first.ID == "" || first.StartedAt.IsZero() || len(first.Notes) != maxActivityNotes || first.NotesLeftOut != 2 {
		t.Errorf("entry = %+v", first)
	}

	sealed, err := os.ReadFile(activityPath(v.path))
	if err != nil {
		t.Fatalf("the sidecar: %v", err)
	}
	if string(sealed) == "" || containsBytes(sealed, "lake.jpg") {
		t.Error("the sidecar names what was deleted in the clear")
	}

	v.Lock()
	if _, err := v.ActivityLog(0, 10); !errors.Is(err, ErrLocked) {
		t.Errorf("reading a locked vault's log: %v", err)
	}
	if err := v.RecordActivity(activityAt("x", time.Now())); !errors.Is(err, ErrLocked) {
		t.Errorf("writing a locked vault's log: %v", err)
	}
	if err := v.Unlock(testPassword); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if page, _ := v.ActivityLog(0, 10); page.Total != 2 {
		t.Errorf("after a lock the log holds %d entries, want 2", page.Total)
	}

	if err := v.ClearActivity(); err != nil {
		t.Fatalf("ClearActivity: %v", err)
	}
	if page, _ := v.ActivityLog(0, 10); page.Total != 0 {
		t.Errorf("a cleared log holds %d entries", page.Total)
	}
}

func containsBytes(data []byte, s string) bool {
	for i := 0; i+len(s) <= len(data); i++ {
		if string(data[i:i+len(s)]) == s {
			return true
		}
	}
	return false
}

// The log is still readable after the password changes.
func TestActivitySurvivesAPasswordChange(t *testing.T) {
	v, _ := newTestVault(t, 3)
	if err := v.RecordActivity(activityAt("before", time.Now())); err != nil {
		t.Fatalf("RecordActivity: %v", err)
	}
	if _, err := v.ChangePassword(context.Background(), testPassword, "another long password here", false); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	page, err := v.ActivityLog(0, 10)
	if err != nil || page.Total != 1 {
		t.Fatalf("after a password change: %+v, %v", page, err)
	}
}

// A delete under a timer says how long each account took to answer.
func TestADeleteTimesEachAccount(t *testing.T) {
	v, _ := newTestVault(t, 3)
	ctx := context.Background()
	var ids []string
	for _, name := range []string{"a.txt", "b.txt"} {
		entry, _, err := v.Upload(ctx, MainScope, "/", name, []byte(name), UploadOptions{})
		if err != nil {
			t.Fatalf("Upload: %v", err)
		}
		ids = append(ids, entry.ID)
	}

	timed, timer := WithAccountTimer(ctx)
	if _, err := v.DeleteMany(timed, ids, nil); err != nil {
		t.Fatalf("DeleteMany: %v", err)
	}
	timings := timer.Timings()
	parts := 0
	for _, a := range timings {
		if a.Name == "" || a.Failed != 0 || a.SlowestMS > a.TotalMS {
			t.Errorf("timing = %+v", a)
		}
		parts += a.Parts
	}
	if len(timings) != 3 || parts == 0 {
		t.Fatalf("timings = %+v, want one per account", timings)
	}
}

// The slowest account comes first, failures are counted, and no timer at all
// is not a crash.
func TestAccountTimerOrdersBySlowest(t *testing.T) {
	_, timer := WithAccountTimer(context.Background())
	timer.note("quick", 10*time.Millisecond, nil)
	timer.note("slow", 2*time.Second, nil)
	timer.note("slow", time.Second, errors.New("refused"))

	got := timer.Timings()
	if len(got) != 2 || got[0].Name != "slow" || got[0].Parts != 2 || got[0].Failed != 1 ||
		got[0].TotalMS != 3000 || got[0].SlowestMS != 2000 {
		t.Fatalf("timings = %+v", got)
	}

	var none *AccountTimer
	none.note("x", time.Second, nil)
	if none.Timings() != nil || accountTimerFrom(context.Background()) != nil {
		t.Error("a missing timer recorded something")
	}
}
