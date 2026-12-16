package vault

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// indexRig is an indexPacer with timers the test fires by hand and a write the
// test holds open, and answers for, as it likes.
type indexRig struct {
	t *testing.T
	p *indexPacer

	mu     sync.Mutex
	timers []*indexTimer

	// started receives a token as each write begins; result is what the
	// write waits on before it returns, and what it returns.
	started chan struct{}
	result  chan error
}

type indexTimer struct {
	r       *indexRig
	d       time.Duration
	f       func()
	stopped bool
}

func (it *indexTimer) Stop() bool {
	it.r.mu.Lock()
	defer it.r.mu.Unlock()
	was := it.stopped
	it.stopped = true
	return !was
}

func newIndexRig(t *testing.T) *indexRig {
	t.Helper()
	r := &indexRig{t: t, started: make(chan struct{}, 16), result: make(chan error)}
	r.p = newIndexPacer(func() error {
		r.started <- struct{}{}
		return <-r.result
	})
	r.p.after = func(d time.Duration, f func()) backupTimer {
		r.mu.Lock()
		defer r.mu.Unlock()
		it := &indexTimer{r: r, d: d, f: f}
		r.timers = append(r.timers, it)
		return it
	}
	return r
}

// armed returns the live timers: created and neither stopped nor fired.
func (r *indexRig) armed() []*indexTimer {
	r.mu.Lock()
	defer r.mu.Unlock()
	var live []*indexTimer
	for _, it := range r.timers {
		if !it.stopped {
			live = append(live, it)
		}
	}
	return live
}

// fire runs the one live timer, as the clock would, and returns its wait.
func (r *indexRig) fire() time.Duration {
	r.t.Helper()
	live := r.armed()
	if len(live) != 1 {
		r.t.Fatalf("%d timers armed, want exactly one", len(live))
	}
	r.mu.Lock()
	live[0].stopped = true
	r.mu.Unlock()
	live[0].f()
	return live[0].d
}

func (r *indexRig) expectStart() {
	r.t.Helper()
	select {
	case <-r.started:
	case <-time.After(2 * time.Second):
		r.t.Fatal("no write started")
	}
}

func (r *indexRig) expectNoStart() {
	r.t.Helper()
	select {
	case <-r.started:
		r.t.Fatal("a write started that should not have")
	case <-time.After(30 * time.Millisecond):
	}
}

// finish lets the running write return err and waits for the pacer to have
// taken note of it.
func (r *indexRig) finish(err error) {
	r.t.Helper()
	r.result <- err
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		r.p.mu.Lock()
		running := r.p.running
		r.p.mu.Unlock()
		if !running {
			return
		}
		time.Sleep(time.Millisecond)
	}
	r.t.Fatal("the write never finished")
}

func TestIndexPacerFoldsABurstIntoOneWrite(t *testing.T) {
	r := newIndexRig(t)

	for i := 0; i < 100; i++ {
		r.p.Touch()
	}
	if got := len(r.armed()); got != 1 {
		t.Fatalf("%d timers armed for a hundred changes, want one", got)
	}
	// Nothing runs until the wait is up: Touch never writes on the spot.
	r.expectNoStart()
	if !r.p.Owed() {
		t.Fatal("a touched pacer should owe a write")
	}

	if wait := r.fire(); wait != MinIndexWait {
		t.Fatalf("first wait is %s, want the minimum %s", wait, MinIndexWait)
	}
	r.expectStart()
	r.finish(nil)

	if len(r.armed()) != 0 || r.p.Owed() {
		t.Fatal("nothing changed since the write, so nothing should be owed")
	}
}

func TestIndexPacerWaitFollowsWhatAWriteCosts(t *testing.T) {
	r := newIndexRig(t)
	for _, c := range []struct {
		cost, want time.Duration
	}{
		{0, MinIndexWait},
		{10 * time.Millisecond, MinIndexWait},
		{time.Second, IndexWriteShare * time.Second},
		{1500 * time.Millisecond, IndexWriteShare * 1500 * time.Millisecond},
		{10 * time.Second, MaxIndexWait},
		{time.Hour, MaxIndexWait},
	} {
		r.p.Wrote(c.cost)
		if got := r.p.Wait(); got != c.want {
			t.Errorf("after a write of %s the wait is %s, want %s", c.cost, got, c.want)
		}
	}
}

func TestIndexPacerAWriteMadeElsewhereCallsOffTheWait(t *testing.T) {
	r := newIndexRig(t)

	r.p.Touch()
	if len(r.armed()) != 1 {
		t.Fatal("touch should arm a wait")
	}
	// Something wrote the index on the spot, carrying the change with it.
	r.p.Wrote(50 * time.Millisecond)

	if len(r.armed()) != 0 || r.p.Owed() {
		t.Fatal("a change already on disk should not be written again")
	}
	r.expectNoStart()
}

func TestIndexPacerAStaleTimerWritesNothing(t *testing.T) {
	r := newIndexRig(t)

	r.p.Touch()
	stale := r.armed()[0]
	r.p.Wrote(0)
	// The callback was already on its way when the wait was called off.
	stale.f()
	r.expectNoStart()
}

func TestIndexPacerAChangeDuringAWriteGetsAWriteOfItsOwn(t *testing.T) {
	r := newIndexRig(t)

	r.p.Touch()
	r.fire()
	r.expectStart()

	// The write is running and has already read the index; this change may
	// have missed it.
	r.p.Touch()
	if len(r.armed()) != 0 {
		t.Fatal("no wait should be armed while a write is running")
	}
	r.finish(nil)

	if len(r.armed()) != 1 {
		t.Fatal("the change that arrived during the write is owed one")
	}
	r.fire()
	r.expectStart()
	r.finish(nil)
	if r.p.Owed() {
		t.Fatal("nothing should be owed once both writes have landed")
	}
}

func TestIndexPacerAChangeTheRunningWriteCarriedIsNotWrittenTwice(t *testing.T) {
	r := newIndexRig(t)

	r.p.Touch()
	r.fire()
	r.expectStart()

	// Touched while the write goroutine was still waiting for the vault's
	// lock — so the write, when it happens, carries it, and says so.
	r.p.Touch()
	r.p.Wrote(10 * time.Millisecond)
	r.finish(nil)

	if len(r.armed()) != 0 || r.p.Owed() {
		t.Fatal("the write reported landing after the change, so the change is on disk")
	}
}

func TestIndexPacerRetriesAFailedWriteLessAndLessOften(t *testing.T) {
	r := newIndexRig(t)
	full := errors.New("no space left on device")

	r.p.Touch()
	want := MinIndexWait
	if wait := r.fire(); wait != want {
		t.Fatalf("first wait %s, want %s", wait, want)
	}
	for i := 0; i < 6; i++ {
		r.expectStart()
		r.finish(full)

		// Still owed, and asked for again — later each time, up to the cap.
		want *= 2
		if want > MaxIndexWait {
			want = MaxIndexWait
		}
		if wait := r.fire(); wait != want {
			t.Fatalf("wait after %d failures is %s, want %s", i+1, wait, want)
		}
	}

	// The disk takes it at last: the vault reports the write, and the next
	// change waits the ordinary time again.
	r.expectStart()
	r.p.Wrote(0)
	r.finish(nil)
	if r.p.Owed() {
		t.Fatal("nothing should be owed after the write landed")
	}
	r.p.Touch()
	if wait := r.fire(); wait != MinIndexWait {
		t.Fatalf("wait after recovering is %s, want %s", wait, MinIndexWait)
	}
	r.expectStart()
	r.finish(nil)
}

func TestIndexPacerAwaitWritesNowAndWaitsForIt(t *testing.T) {
	r := newIndexRig(t)

	r.p.Touch()
	done := make(chan struct{})
	go func() {
		r.p.Await()
		close(done)
	}()

	// Await does not wait out the timer: it starts the write itself.
	r.expectStart()
	select {
	case <-done:
		t.Fatal("Await returned while the write was still running")
	case <-time.After(30 * time.Millisecond):
	}
	r.finish(nil)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Await never returned")
	}
	if len(r.armed()) != 0 {
		t.Fatal("the wait Await cut short should not still be armed")
	}
}

func TestIndexPacerAwaitWithNothingOwedReturnsAtOnce(t *testing.T) {
	r := newIndexRig(t)
	done := make(chan struct{})
	go func() {
		r.p.Await()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Await blocked with nothing to wait for")
	}
	r.expectNoStart()
}
