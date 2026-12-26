package vault

import (
	"testing"
	"time"
)

func TestAnAccountRestsAfterThreeRefusalsInARow(t *testing.T) {
	var r accountRests
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)

	for i := 1; i < replicaRestStrikes; i++ {
		r.failed("a", "refused", now)
		if got := r.resting(now); got != nil {
			t.Fatalf("resting after %d refusal(s) = %v, want none yet", i, got)
		}
	}
	r.failed("a", "refused again", now)
	if got := r.resting(now); len(got) != 1 || got["a"] != "refused again" {
		t.Fatalf("resting after %d refusals = %v, want the account with its last reason", replicaRestStrikes, got)
	}
	if until, ok := r.wakes(now); !ok || !until.Equal(now.Add(replicaRestFor)) {
		t.Errorf("wakes = %v, %v; want the end of the rest", until, ok)
	}
	if list := r.list(now); len(list) != 1 || list[0].AccountID != "a" || !list[0].Until.Equal(now.Add(replicaRestFor)) {
		t.Errorf("list = %+v", list)
	}
}

func TestARestRunsOutAndOneMoreRefusalRenewsIt(t *testing.T) {
	var r accountRests
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	for i := 0; i < replicaRestStrikes; i++ {
		r.failed("a", "refused", now)
	}

	later := now.Add(replicaRestFor)
	if got := r.resting(later); got != nil {
		t.Fatalf("resting once the rest ran out = %v, want none: the next write is the probe", got)
	}
	if _, ok := r.wakes(later); ok {
		t.Error("wakes names a rest that has run out")
	}

	// The probe is refused: rested again at once, not after three more.
	r.failed("a", "still refused", later)
	if got := r.resting(later); got["a"] != "still refused" {
		t.Errorf("resting after the probe was refused = %v, want the account back in it", got)
	}
}

func TestAWriteTakenForgetsTheAccount(t *testing.T) {
	var r accountRests
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	for i := 0; i < replicaRestStrikes; i++ {
		r.failed("a", "refused", now)
	}
	r.failed("b", "refused", now)

	r.succeeded("a")
	if got := r.resting(now); got != nil {
		t.Fatalf("resting after a write was taken = %v, want none", got)
	}
	// And the count starts over: two more refusals are not a rest.
	r.failed("a", "refused", now)
	r.failed("a", "refused", now)
	if got := r.resting(now); got != nil {
		t.Errorf("resting = %v; the strikes from before the success were kept", got)
	}

	r.reset()
	r.failed("b", "refused", now)
	r.failed("b", "refused", now)
	if got := r.resting(now); got != nil {
		t.Errorf("resting = %v; reset kept b's earlier strike", got)
	}
}
