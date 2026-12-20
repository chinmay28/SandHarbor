package davfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// A file arriving over the share in parts, and being put back together.
//
// A PUT is one request for one file, and for a film that is one request that
// runs for as long as the film takes to send. Anything that cuts it — a phone
// leaving the Wi-Fi, a TV stick put to sleep, the sender itself reading from
// somewhere that hung up — fails it whole, and the next try starts again at
// the first byte. A sender that is only passing the bytes along, with nowhere
// to keep them, cannot even try again without fetching them all a second time.
//
// So a sender may send a file a part at a time instead: each PUT carries a
// Content-Range saying which bytes of the file it holds, and the parts are
// appended, in order, to a file on this machine's disk. A part that does not
// arrive whole is taken back off again, so what is here is always a whole
// number of parts and the sender only ever repeats the one that was cut. When
// the last part has landed the file is stored into the vault exactly as a PUT
// of the whole of it would have been. See partial.go for the requests.
//
// This type is only the putting back together. It knows nothing of vaults:
// the spool it writes into and the storing of the finished file are handed to
// it by the caller.

const (
	// maxPartSize is the most one part may hold. Large enough that a fast
	// link is not spent on request overhead, small enough that a part cut
	// short is seconds of sending to repeat.
	maxPartSize = 64 << 20

	// maxOpenPartUploads is how many files may be part-way here at once on
	// one share. Each is a file on this machine's disk, so the ceiling is on
	// that.
	maxOpenPartUploads = 8

	// partUploadIdle is how long an upload may go without a part before it is
	// given up on and what had arrived removed. Long enough for a sender to
	// come back from a dropped connection or a restart; short enough that an
	// abandoned film is not on the disk tomorrow.
	partUploadIdle = 30 * time.Minute

	// partStoreWait is how long the request that completed an upload waits
	// for the file to be stored before answering that it is still being
	// stored. Storing a film across slow accounts takes far longer than any
	// client waits on a quiet connection, so past this the sender asks again
	// rather than holding the request open.
	partStoreWait = 10 * time.Second
)

var (
	errTooManyPartUploads = errors.New("too many files are already arriving in parts; wait for one to finish")
	errPartShort          = errors.New("the part did not arrive whole, and was discarded")
	errPartTooLong        = errors.New("more was sent than the part was said to hold; it was discarded")
	errPartTotalChanged   = errors.New("that is not the length this file was said to have")
)

// errPartOffset is a part that does not start where the file has got to, or a
// file asked to be finished before all of it arrived. Received is where it has
// got to, which is where the next part must start.
type errPartOffset struct {
	Received int64
}

func (e *errPartOffset) Error() string {
	return fmt.Sprintf("that does not start where the upload has got to (%d bytes)", e.Received)
}

// partUpload is one file part-way here.
type partUpload struct {
	mu sync.Mutex

	// spool holds what has arrived, and discard removes it.
	spool   *os.File
	discard func()

	received int64
	// total is how long the whole file is, or -1 until a part says.
	total int64
	// closed is an upload that is over: stored, given up on, or stopped.
	closed bool
	// run is the storing under way, or nil when none is.
	run *storeRun

	// touched is when a part last landed, in nanoseconds: read by the sweep
	// without the lock above, which a part in flight is holding.
	touched atomic.Int64
}

// storeRun is one attempt at storing a finished upload. done is closed when
// it ends, and err is why it failed, written before done is closed.
type storeRun struct {
	done   chan struct{}
	cancel context.CancelFunc
	err    error
}

// partUploads holds the files part-way here on one share, by the path each
// is bound for.
type partUploads struct {
	mu   sync.Mutex
	open map[string]*partUpload

	idle time.Duration
	// now is time.Now everywhere but in tests.
	now func() time.Time

	// storing counts the uploads being stored into the vault at this moment,
	// for the endpoint to report as work in flight.
	storing atomic.Int64
}

func newPartUploads() *partUploads {
	return &partUploads{open: map[string]*partUpload{}, idle: partUploadIdle, now: time.Now}
}

func (u *partUploads) find(path string) *partUpload {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.open[path]
}

// progress reports how much of the file bound for path has arrived, how long
// it was said to be (-1 if nobody has said), and whether it is being stored
// right now. ok is false when nothing is arriving there.
func (u *partUploads) progress(path string) (received, total int64, storing, ok bool) {
	up := u.find(path)
	if up == nil {
		return 0, -1, false, false
	}
	up.mu.Lock()
	defer up.mu.Unlock()
	if up.closed {
		return 0, -1, false, false
	}
	return up.received, up.total, up.run != nil, true
}

// write appends one part — length bytes that start at start — and answers
// with how much of the file has now arrived.
//
// A part that starts at 0 begins the file: newSpool makes somewhere to put
// it, and anything that had arrived for the same path before is dropped, which
// is how a sender starts over. Any other part must start exactly where the
// file has got to; one that does not is refused with *errPartOffset and
// nothing is written — which is also how a sender whose last answer was lost
// finds out that the part landed.
//
// The part is all or nothing. If the body ends early, or runs past length,
// what was written of it is taken back off and the upload is where it was.
func (u *partUploads) write(path string, start, length, total int64, body io.Reader,
	newSpool func() (*os.File, func(), error)) (int64, error) {

	up := u.find(path)
	if start == 0 {
		var err error
		if up, err = u.begin(path, up, newSpool); err != nil {
			var misplaced *errPartOffset
			if errors.As(err, &misplaced) {
				return misplaced.Received, err
			}
			return 0, err
		}
	}
	if up == nil {
		return 0, &errPartOffset{Received: 0}
	}

	up.mu.Lock()
	defer up.mu.Unlock()
	if up.closed {
		return 0, &errPartOffset{Received: 0}
	}
	if up.run != nil || start != up.received {
		return up.received, &errPartOffset{Received: up.received}
	}
	if total >= 0 {
		if up.total >= 0 && up.total != total {
			return up.received, errPartTotalChanged
		}
		up.total = total
	}

	n, err := io.CopyN(io.NewOffsetWriter(up.spool, start), body, length)
	if err == nil {
		// One byte past the end is read for, so that too much is caught as
		// too much rather than quietly cut to fit.
		var extra [1]byte
		if m, _ := io.ReadFull(body, extra[:]); m > 0 {
			err = errPartTooLong
		}
	} else if n < length {
		err = errPartShort
	}
	if err != nil {
		// Back to where the part began. A truncate that fails leaves bytes
		// past received that the next part simply writes over.
		_ = up.spool.Truncate(start)
		return up.received, err
	}

	up.received += length
	up.touched.Store(u.now().UnixNano())
	return up.received, nil
}

// begin opens an upload for path in place of the one already there, if any.
// One that is being stored at this moment is not replaced: every byte of it
// arrived, and the sender starting again has only not heard so yet.
func (u *partUploads) begin(path string, old *partUpload, newSpool func() (*os.File, func(), error)) (*partUpload, error) {
	if old != nil {
		old.mu.Lock()
		received, busy := old.received, old.run != nil && !old.closed
		old.mu.Unlock()
		if busy {
			return nil, &errPartOffset{Received: received}
		}
		u.abort(path)
	}
	u.sweep()

	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.open) >= maxOpenPartUploads {
		return nil, errTooManyPartUploads
	}
	spool, discard, err := newSpool()
	if err != nil {
		return nil, err
	}
	up := &partUpload{spool: spool, discard: discard, total: -1}
	up.touched.Store(u.now().UnixNano())
	u.open[path] = up
	return up, nil
}

// finish stores the file bound for path, now that all total bytes of it have
// arrived, by handing the spool to store. It reports whether the file is
// stored, and if the storing failed, why.
//
// The storing is not the request's: it runs on, on a context of its own, if
// the sender stops waiting or goes away, because every byte is already here
// and sending them again would gain nothing. finish waits up to wait for it;
// stored is false with no error when it is still going, and asking again
// joins the same storing rather than starting another. A storing that failed
// leaves the upload as it was, whole, so that asking again tries again.
func (u *partUploads) finish(ctx context.Context, path string, total int64, wait time.Duration,
	store func(ctx context.Context, spool *os.File, size int64) error) (stored bool, err error) {

	up := u.find(path)
	if up == nil {
		return false, &errPartOffset{Received: 0}
	}

	up.mu.Lock()
	if up.closed {
		up.mu.Unlock()
		return false, &errPartOffset{Received: 0}
	}
	run := up.run
	if run == nil {
		if up.total >= 0 && up.total != total {
			up.mu.Unlock()
			return false, errPartTotalChanged
		}
		if up.received != total {
			received := up.received
			up.mu.Unlock()
			return false, &errPartOffset{Received: received}
		}
		up.total = total

		storeCtx, cancel := context.WithCancel(context.Background())
		run = &storeRun{done: make(chan struct{}), cancel: cancel}
		up.run = run
		u.storing.Add(1)
		go u.store(storeCtx, path, up, run, store)
	}
	up.mu.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-run.done:
		return run.err == nil, run.err
	case <-timer.C:
		return false, nil
	case <-ctx.Done():
		return false, nil
	}
}

// store runs one attempt at storing an upload, and settles what becomes of
// the upload by how it came out.
func (u *partUploads) store(ctx context.Context, path string, up *partUpload, run *storeRun,
	store func(ctx context.Context, spool *os.File, size int64) error) {

	defer u.storing.Add(-1)
	defer run.cancel()

	err := store(ctx, up.spool, up.total)

	up.mu.Lock()
	up.run = nil
	switch {
	case up.closed:
		// Stopped while it was being stored: the spool was left for this to
		// remove, since the storing was still reading it.
		up.discard()
		if err == nil {
			err = errors.New("the upload was stopped")
		}
	case err == nil:
		up.closed = true
		up.discard()
	default:
		// Kept, whole, for the sender to ask again — for as long as an
		// upload is kept without hearing from its sender.
		up.touched.Store(u.now().UnixNano())
	}
	closed := up.closed
	up.mu.Unlock()

	if closed {
		u.forget(path, up)
	}
	run.err = err
	close(run.done)
}

// forget takes an upload out of the set, unless another has since been begun
// for the same path.
func (u *partUploads) forget(path string, up *partUpload) {
	u.mu.Lock()
	if u.open[path] == up {
		delete(u.open, path)
	}
	u.mu.Unlock()
}

// abort gives up the upload bound for path, removes what had arrived of it,
// and reports whether there was one.
func (u *partUploads) abort(path string) bool {
	u.mu.Lock()
	up, ok := u.open[path]
	delete(u.open, path)
	u.mu.Unlock()
	if !ok {
		return false
	}
	up.drop()
	return true
}

// drop closes an upload, once, waiting out a part in flight. One that is
// being stored is told to stop, and its spool is removed when it has.
func (up *partUpload) drop() {
	up.mu.Lock()
	defer up.mu.Unlock()
	if up.closed {
		return
	}
	up.closed = true
	if up.run != nil {
		up.run.cancel()
		return
	}
	up.discard()
}

// stopAll gives every upload up. Locking the vault calls it: what has arrived
// is plaintext on the disk, and nothing can be stored with the keys gone.
func (u *partUploads) stopAll() {
	u.mu.Lock()
	dropped := u.open
	u.open = map[string]*partUpload{}
	u.mu.Unlock()

	for _, up := range dropped {
		up.drop()
	}
}

// count is how many uploads are part-way here.
func (u *partUploads) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.open)
}

// sweep gives up on the uploads that have gone too long without a part. One
// being stored is not idle, however long the storing takes.
func (u *partUploads) sweep() {
	u.mu.Lock()
	var stale []*partUpload
	for path, up := range u.open {
		if u.now().Sub(time.Unix(0, up.touched.Load())) <= u.idle {
			continue
		}
		if !up.mu.TryLock() {
			// A part is landing, or the upload is being finished.
			continue
		}
		busy := up.run != nil
		up.mu.Unlock()
		if busy {
			continue
		}
		stale = append(stale, up)
		delete(u.open, path)
	}
	u.mu.Unlock()

	for _, up := range stale {
		up.drop()
	}
}
