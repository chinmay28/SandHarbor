package vault

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/provider"
)

// stalledAccount is an account whose erases wait on hold before they are
// carried out: a cloud that is slow, or — while hold stays shut — one that
// has stopped answering.
type stalledAccount struct {
	provider.Provider
	asked atomic.Int32
	hold  chan struct{}
}

func (s *stalledAccount) Delete(ctx context.Context, key string) error {
	s.asked.Add(1)
	<-s.hold
	return s.Provider.Delete(ctx, key)
}

// stall puts a stalledAccount in front of the account at root.
func stall(t *testing.T, v *Vault, root string) *stalledAccount {
	t.Helper()
	id := providerHolding(t, v, root)
	v.liveMu.Lock()
	defer v.liveMu.Unlock()
	real, ok := v.live[id]
	if !ok {
		t.Fatalf("no live backend for %s", id)
	}
	s := &stalledAccount{Provider: real, hold: make(chan struct{})}
	v.live[id] = s
	return s
}

func shortEraseGrace(t *testing.T, grace time.Duration) {
	t.Helper()
	was := eraseGrace
	eraseGrace = grace
	t.Cleanup(func() { eraseGrace = was })
}

func uploadNamed(t *testing.T, v *Vault, name string) *Entry {
	t.Helper()
	entry, _, err := v.Upload(context.Background(), MainScope, "/", name, []byte("the contents of "+name), UploadOptions{})
	if err != nil {
		t.Fatalf("Upload %s: %v", name, err)
	}
	return entry
}

func lateEntries(t *testing.T, v *Vault) []Activity {
	t.Helper()
	page, err := v.ActivityLog(0, 0)
	if err != nil {
		t.Fatalf("ActivityLog: %v", err)
	}
	var out []Activity
	for _, a := range page.Entries {
		if a.Kind == ActivityErase {
			out = append(out, a)
		}
	}
	return out
}

// A delete does not wait out an account that is slow to erase: the file
// leaves the listing after the grace, the delete says what it left running,
// and the part is erased when the account gets to it — which the activity
// log then says.
func TestADeleteLeavesASlowAccountToFinishBehindIt(t *testing.T) {
	shortEraseGrace(t, 100*time.Millisecond)
	v, roots := newTestVault(t, 3)
	entry := uploadNamed(t, v, "lake.jpg")
	v.AwaitBackupSync()
	slow := stall(t, v, roots[1])
	held := len(objectsOn(t, roots[1]))

	started := time.Now()
	warnings, err := v.Delete(context.Background(), entry.ID)
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if took := time.Since(started); took > 3*time.Second {
		t.Fatalf("the delete waited %v on a slow account", took)
	}
	if _, err := v.Entry(entry.ID); err == nil {
		t.Error("the file is still listed")
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "cloud-b is slow to answer: 1 part there is still being erased") {
		t.Errorf("warnings = %q", warnings)
	}
	if got := len(objectsOn(t, roots[1])); got != held {
		t.Fatalf("the slow account holds %d objects, held %d: the test's account is not slow", got, held)
	}
	if entries := lateEntries(t, v); len(entries) != 0 {
		t.Errorf("the activity log speaks of an erase still out: %+v", entries)
	}

	// While it is slow, the next delete does not wait on it even the grace.
	second := uploadNamed(t, v, "hill.jpg")
	shortEraseGrace(t, time.Minute)
	started = time.Now()
	warnings, err = v.Delete(context.Background(), second.ID)
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if took := time.Since(started); took > 10*time.Second {
		t.Fatalf("the second delete waited %v on an account known to be slow", took)
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "cloud-b is slow to answer") {
		t.Errorf("warnings = %q", warnings)
	}

	// The account gets to them.
	close(slow.hold)
	v.late.wg.Wait()
	if got := len(objectsOn(t, roots[1])); got != held-1 {
		// held was counted after lake.jpg and before hill.jpg: both gone
		// leaves one fewer than then.
		t.Errorf("the slow account holds %d objects once it answered, want %d", got, held-1)
	}
	entries := lateEntries(t, v)
	if len(entries) != 1 {
		t.Fatalf("late erases in the activity log: %+v", entries)
	}
	if e := entries[0]; e.Outcome != ActivityDone || e.Files != 2 || e.Of != 2 || len(e.Notes) != 0 ||
		e.What != "2 parts left with cloud-b" || len(e.Accounts) != 1 || e.Accounts[0].Parts != 2 {
		t.Errorf("the entry = %+v", e)
	}
}

// An account that does not answer at all is asked once: what is deleted
// after that leaves its part behind without a deadline apiece, and the log
// names the parts as strays.
func TestADeleteStopsAskingAnAccountThatHasGoneSilent(t *testing.T) {
	shortEraseGrace(t, 20*time.Millisecond)
	shortEraseDeadline(t)
	objectEraseTimeout = 200 * time.Millisecond
	v, roots := newTestVault(t, 3)
	first, second := uploadNamed(t, v, "lake.jpg"), uploadNamed(t, v, "hill.jpg")
	v.AwaitBackupSync()
	silent := stall(t, v, roots[2])
	t.Cleanup(func() { close(silent.hold) })
	held := len(objectsOn(t, roots[2]))

	if _, err := v.Delete(context.Background(), first.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	v.late.wg.Wait()
	entries := lateEntries(t, v)
	if len(entries) != 1 || entries[0].Outcome != ActivityFailed || entries[0].Files != 0 || entries[0].Of != 1 ||
		len(entries[0].Notes) != 1 || !strings.Contains(entries[0].Notes[0], "part ") ||
		!strings.Contains(entries[0].Notes[0], "did not answer in time") {
		t.Fatalf("after the first delete: %+v", entries)
	}
	asked := silent.asked.Load()

	report, err := v.DeleteMany(context.Background(), []string{second.ID}, nil)
	if err != nil || report.Deleted != 1 {
		t.Fatalf("DeleteMany: %+v %v", report, err)
	}
	v.late.wg.Wait()
	if again := silent.asked.Load(); again != asked {
		t.Errorf("a silent account was asked %d more times", again-asked)
	}
	if entries = lateEntries(t, v); len(entries) != 2 || !strings.Contains(entries[0].Notes[0], "stopped answering") {
		t.Errorf("after the second delete: %+v", entries)
	}
	if got := len(objectsOn(t, roots[2])); got != held {
		t.Errorf("the silent account holds %d objects, held %d", got, held)
	}
}

// An account that answers inside the grace is an account to wait on again.
func TestAnAccountThatAnswersIsWaitedOnAgain(t *testing.T) {
	var l lateErases
	a := l.account("id", "cloud", 2)
	l.leave(a)
	if !l.slow(a) {
		t.Fatal("an account an erase was left with is not slow")
	}
	l.heard(a, 2*eraseGrace, nil)
	if !l.slow(a) || l.silent(a) {
		t.Error("an answer past the grace")
	}
	l.heard(a, 0, errEraseUnanswered)
	if !l.slow(a) || !l.silent(a) {
		t.Error("no answer at all")
	}
	l.heard(a, 0, errAccountSilent)
	if !l.silent(a) {
		t.Error("an erase that was not sent was read as an answer")
	}
	l.heard(a, time.Millisecond, nil)
	if l.slow(a) || l.silent(a) {
		t.Error("an answer inside the grace left the account slow")
	}
	if again := l.account("id", "renamed", 2); again != a {
		t.Error("one account, two records")
	}
}

func TestLateNotes(t *testing.T) {
	got := lateNotes(map[string]int{"b": 3, "a": 1})
	if len(got) != 2 || !strings.HasPrefix(got[0], "a is slow to answer: 1 part there is still") ||
		!strings.HasPrefix(got[1], "b is slow to answer: 3 parts there are still") {
		t.Errorf("notes = %q", got)
	}
	if got := lateNotes(nil); len(got) != 0 {
		t.Errorf("nothing left behind: %q", got)
	}
}
