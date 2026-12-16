package vault

import (
	"sync"
	"time"
)

// Writing the index behind the changes rather than on each of them.
//
// A write of the vault file is the whole index: every row encoded, sealed and
// synced to disk. It costs time in proportion to what the vault already
// holds, not to what changed — three quarters of a second at 57,000 files on
// a desktop — and it was paid once per file stored. A folder of eight
// thousand pictures arriving was therefore eight thousand writes of the whole
// index, each one holding the vault's lock, and the pictures themselves were
// a hundredth of the work.
//
// An indexPacer is the answer to *when* such a write happens once it no
// longer has to happen on the spot. The vault changes its index in memory,
// says so (Touch), and carries on; the pacer runs one write for however many
// changes arrived while it waited. What the wait trades away is stated in
// one place, persistSoonLocked, which is the only thing that defers a write.
//
// The wait follows the cost. A write that took a second is not worth making
// every two — that would be a third of the machine's time spent re-sealing
// the same rows — so the pacer waits IndexWriteShare times as long as the
// last write took, kept between MinIndexWait and MaxIndexWait. A small vault
// is therefore never more than a couple of seconds behind its disk, and a
// large one spends about a tenth of its time writing whatever its size.
//
// Like the backupPacer it knows nothing about vaults: it is handed the write
// to run, and a clock and timer it can be tested on.

const (
	// MinIndexWait is the least time a deferred change waits for its write,
	// and so the least a burst of changes is folded over.
	MinIndexWait = 2 * time.Second

	// MaxIndexWait is the most a deferred change waits, however long the
	// index takes to write: the longest a file can be stored and not yet
	// recorded on disk, apart from the write itself.
	MaxIndexWait = 30 * time.Second

	// IndexWriteShare is how many times longer than the last write the pacer
	// waits before the next. Nine waits to one write is a tenth of the time
	// spent writing.
	IndexWriteShare = 9
)

// indexPacer decides when a deferred write of the index runs.
//
// Its methods never block except Await, and none of them runs the write on
// the caller's goroutine, which is what lets the vault call them while
// holding its own lock.
type indexPacer struct {
	mu   sync.Mutex
	idle sync.Cond

	// write makes the index on disk agree with the one in memory. It is
	// called on a goroutine of the pacer's own, never with mu held and never
	// twice at once. An error means the changes are still owed.
	write func() error

	// after is time.AfterFunc, except in tests.
	after func(time.Duration, func()) backupTimer

	// cost is how long the most recent write took, by whatever route it was
	// made. Zero until one has been.
	cost time.Duration

	// failed counts the pacer's own writes that have failed in a row. Each
	// one doubles the wait before the next try, up to MaxIndexWait, so a
	// disk that is full is asked again at a decent interval rather than
	// every two seconds.
	failed int

	running bool // a write is on its goroutine
	pending bool // a change arrived while it ran, and is owed a write

	// timer is the armed wait, or nil. armed is its generation, so that a
	// timer stopped too late to prevent its callback is recognised as stale.
	timer backupTimer
	armed uint64
}

// newIndexPacer returns a pacer that runs write on the real clock.
func newIndexPacer(write func() error) *indexPacer {
	p := &indexPacer{
		write: write,
		after: func(d time.Duration, f func()) backupTimer {
			return time.AfterFunc(d, f)
		},
	}
	p.idle.L = &p.mu
	return p
}

// Touch says the index in memory has a change the disk does not, and makes
// sure a write is coming. A change that arrives while one is already waiting
// rides along with it.
func (p *indexPacer) Touch() {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.running {
		p.pending = true
		return
	}
	if p.timer != nil {
		return
	}
	p.armLocked()
}

// Wrote says a write of the index has just landed and how long it took,
// whoever made it. Everything touched before now is on disk, so a wait that
// was armed for it is called off.
//
// The vault calls it from inside every index write — the pacer's own and the
// ones made on the spot alike — which is how a deferred change that a later,
// immediate write happened to carry is not then written a second time.
func (p *indexPacer) Wrote(cost time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.cost = cost
	p.failed = 0
	p.pending = false
	p.disarmLocked()
	p.idle.Broadcast()
}

// Wait is how long a change touched now would wait for its write.
func (p *indexPacer) Wait() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitLocked()
}

// Owed reports whether a write is waiting or running.
func (p *indexPacer) Owed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running || p.timer != nil || p.pending
}

// Await runs any write that is waiting, now rather than when its wait is up,
// and blocks until nothing is running. It is for callers that need the disk
// settled before they go on — a process about to exit, a test.
//
// A write that fails is not tried again here: the pacer has armed its own
// retry, and Await returns leaving it armed.
func (p *indexPacer) Await() {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.running && p.timer != nil {
		p.disarmLocked()
		p.startLocked()
	}
	for p.running {
		p.idle.Wait()
	}
}

// waitLocked is the wait the next write is owed: IndexWriteShare times the
// last write, within the bounds, doubled for each failure in a row.
func (p *indexPacer) waitLocked() time.Duration {
	wait := p.cost * IndexWriteShare
	if wait < MinIndexWait {
		wait = MinIndexWait
	}
	for i := 0; i < p.failed && wait < MaxIndexWait; i++ {
		wait *= 2
	}
	if wait > MaxIndexWait {
		wait = MaxIndexWait
	}
	return wait
}

// armLocked starts the wait. mu must be held, nothing must be running, and
// no timer must be armed.
func (p *indexPacer) armLocked() {
	p.armed++
	generation := p.armed
	p.timer = p.after(p.waitLocked(), func() { p.fire(generation) })
}

// fire is the armed timer's callback.
func (p *indexPacer) fire(generation uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.timer == nil || generation != p.armed {
		// Disarmed after this callback was already on its way.
		return
	}
	p.timer = nil
	if p.running {
		p.pending = true
		return
	}
	p.startLocked()
}

// disarmLocked cancels the armed timer, if any. mu must be held.
func (p *indexPacer) disarmLocked() {
	if p.timer == nil {
		return
	}
	p.timer.Stop()
	p.timer = nil
	// Bump the generation so a callback that beat Stop finds itself stale.
	p.armed++
}

// startLocked runs one write on its own goroutine. mu must be held and
// nothing must be running.
func (p *indexPacer) startLocked() {
	p.pending = false
	p.running = true
	go func() {
		err := p.write()
		p.finished(err)
	}()
}

// finished is the write goroutine's last act: rest, or line up the next one
// — for what arrived while it ran, or for what it failed to write.
func (p *indexPacer) finished(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.running = false
	if err != nil {
		p.failed++
		p.pending = true
	}
	if p.pending && p.timer == nil {
		p.pending = false
		p.armLocked()
	}
	p.idle.Broadcast()
}
