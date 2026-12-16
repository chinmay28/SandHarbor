package vault

import (
	"fmt"
	"log"
	"sync"
	"time"
)

// The vault's half of writing the index behind its changes. The timing is
// indexpace.go's; what is deferred, and what that costs, is here.
//
// # What is deferred
//
// Only persistSoonLocked defers a write, and only three things call it: an
// upload recording the file it has just stored, Mkdir, and Move. They are the
// changes a transfer makes once per file, and they share the property that
// makes waiting safe — losing one costs nothing that cannot be done again:
//
//   - An upload not yet recorded has its parts on the accounts and no row.
//     The parts are strays the scan finds; the file is still wherever it came
//     from, and sending it again stores it.
//   - A folder not yet recorded is an empty folder that was never made.
//   - A rename not yet recorded is a file still under its old name.
//
// Everything else — a delete, a move between accounts, a password change, a
// setting — is written on the spot as it always was, and carries whatever
// deferred changes are waiting with it.
//
// # What it never does
//
// A deferred write never lets the disk say something the accounts contradict.
// The one way it could is an upload that replaces a file: the row on disk
// still names the old parts until the write lands, so erasing them at once —
// which is what an upload does when its write is immediate — would leave, for
// the length of the wait, an index on disk naming parts that are gone. So the
// erasing waits too: afterIndexWriteLocked runs it once the write that drops
// the old row is on disk, and not before.
//
// And nothing is compared with, or replaced by, an index from somewhere else
// while changes are waiting: the fold of another machine's copy, the push of
// this one's to the accounts, an unlock over an open vault and a password
// change all settle the index first (settleIndexLocked). Locking does too.
//
// # When it is on
//
// Off unless asked for (SetIndexWriteBehind), and the server asks. A command
// that stores a file and exits has nothing to wait behind, and a test that
// stores a file expects to find it on disk.

// indexBehind is what the vault keeps for the deferred write. It is guarded
// by Vault.mu apart from pace and work, which guard themselves.
type indexBehind struct {
	// on is whether persistSoonLocked defers at all.
	on bool

	// dirty says the index in memory holds a change the disk does not.
	dirty bool

	// after is what to run once the next write has landed: the erasing of
	// parts whose rows that write drops.
	after []func()

	// pace decides when the deferred write runs.
	pace *indexPacer

	// work counts the after-write runs still going, so that a lock or a
	// shutdown can let them finish with the keys they need.
	work workCount
}

// SetIndexWriteBehind chooses whether an upload, a new folder and a rename
// wait for the index to be written rather than writing it themselves. Turning
// it off writes whatever was waiting.
func (v *Vault) SetIndexWriteBehind(on bool) {
	v.mu.Lock()
	v.behind.on = on
	var err error
	if !on {
		err = v.settleIndexLocked()
	}
	v.mu.Unlock()
	if err != nil {
		log.Printf("could not write the index: %v", err)
	}
}

// IndexWriteBehind reports whether index writes are deferred, and how long a
// change made now would wait for its write.
func (v *Vault) IndexWriteBehind() (on bool, wait time.Duration) {
	v.mu.RLock()
	on = v.behind.on
	v.mu.RUnlock()
	return on, v.behind.pace.Wait()
}

// SettleIndex writes the index now if a deferred change is waiting, and waits
// for whatever that write lets loose — the erasing of replaced parts — to
// finish. A process about to stop calls it; so does a lock.
func (v *Vault) SettleIndex() error {
	v.mu.Lock()
	err := v.settleIndexLocked()
	v.mu.Unlock()
	v.behind.work.wait()
	return err
}

// persistSoonLocked records an index change that can wait for its write: one
// whose loss, if the machine stopped first, costs only doing it again. See the
// top of this file for which changes those are.
//
// It reports whether the write is still to come. When it is not — write-behind
// is off — the write has been made and err is its result, exactly as
// persistLocked would have returned it. When it is, nothing has touched the
// disk and nothing can have failed yet: a write that fails later is logged
// and tried again, and the change stays in memory until it lands.
func (v *Vault) persistSoonLocked() (deferred bool, err error) {
	if !v.behind.on {
		return false, v.persistLocked()
	}
	if v.vaultKey == nil {
		return false, ErrLocked
	}
	v.behind.dirty = true
	v.behind.pace.Touch()
	return true, nil
}

// afterIndexWriteLocked runs fn, on a goroutine of its own, once the next
// write of the index has landed — and not at all if the vault locks without
// one landing. It is for work that is only safe once the disk has stopped
// naming something: erasing the parts of a file an upload replaced.
func (v *Vault) afterIndexWriteLocked(fn func()) {
	v.behind.after = append(v.behind.after, fn)
}

// settleIndexLocked writes the index if a deferred change is waiting. Callers
// about to compare the index with a copy from elsewhere, or to replace it,
// call this first; so does anything about to drop the keys.
func (v *Vault) settleIndexLocked() error {
	if !v.behind.dirty || v.vaultKey == nil {
		return nil
	}
	if err := v.persistLocked(); err != nil {
		return fmt.Errorf("writing the changes the index was waiting to record: %w", err)
	}
	return nil
}

// indexWrittenLocked is every successful index write's last act: nothing is
// waiting any more, the pacer learns what a write costs, and whatever was
// waiting on the write is let go.
func (v *Vault) indexWrittenLocked(cost time.Duration) {
	v.behind.dirty = false
	v.behind.pace.Wrote(cost)

	after := v.behind.after
	v.behind.after = nil
	if len(after) == 0 {
		return
	}
	v.behind.work.begin()
	go func() {
		defer v.behind.work.end()
		for _, fn := range after {
			fn()
		}
	}()
}

// writeIndexBehind is the deferred write, as the pacer runs it.
func (v *Vault) writeIndexBehind() error {
	v.mu.Lock()
	defer v.mu.Unlock()

	err := v.settleIndexLocked()
	if err != nil {
		log.Printf("%v — what was stored since the last write is on the accounts and in memory, "+
			"and will be written when the disk takes it", err)
	}
	return err
}

// dropIndexBehindLocked forgets what was waiting, for a vault whose index is
// leaving memory. Anything it forgets that never reached the disk is lost,
// and said so: the parts are on the accounts for the stray-parts scan.
func (v *Vault) dropIndexBehindLocked() {
	if v.behind.dirty {
		log.Printf("the vault locked with index changes that could not be written; " +
			"files stored in the last few seconds are on the accounts but not in the index")
	}
	v.behind.dirty = false
	v.behind.after = nil
}

// workCount counts pieces of background work so that something can wait for
// them all to finish. It is a sync.WaitGroup that may be added to while it is
// being waited on, which a WaitGroup may not.
type workCount struct {
	mu   sync.Mutex
	cond *sync.Cond
	n    int
}

func (w *workCount) begin() {
	w.mu.Lock()
	w.n++
	w.mu.Unlock()
}

func (w *workCount) end() {
	w.mu.Lock()
	w.n--
	if w.n == 0 && w.cond != nil {
		w.cond.Broadcast()
	}
	w.mu.Unlock()
}

// wait blocks until no work is running.
func (w *workCount) wait() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cond == nil {
		w.cond = sync.NewCond(&w.mu)
	}
	for w.n > 0 {
		w.cond.Wait()
	}
}
