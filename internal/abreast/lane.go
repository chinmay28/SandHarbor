package abreast

import (
	"context"
	"sync"
)

// Lane runs pieces of work through a Gate and settles their results in the
// order the pieces were started, whatever order they finished in.
//
// The order is the point. A job that used to run one piece at a time kept a
// tally as it went, listed what failed in the order it was reached, and said
// "file 40 of 8,000" while it worked. Run abreast and reported as each piece
// happens to finish, all three turn into a shuffle. A Lane keeps a finished
// piece's result until every piece started before it has been settled, so
// the settle function sees piece 0, then 1, then 2 — the same calls, with
// the same arguments, a one-at-a-time run would have made.
//
// # Who may call what
//
// Go, Alone, Done and Wait are for the one goroutine that is handing out the
// work; they are not safe to call from several at once. Tell is for the work
// itself and may be called from anywhere.
//
// # What runs when
//
// settle, the function given to OnTurn, and the function handed to Tell are
// never run two at once, so between them they may share state with no lock
// of their own. They run on whichever goroutine happened to finish the piece
// that was being waited for, and while one runs no other piece can settle or
// report, so they should be brief. None of them may call back into the Lane.
//
// The zero value is not usable; see NewLane.
type Lane[T any] struct {
	gate   *Gate
	settle func(seq int, result T)
	turn   func(head int)

	// mu guards the fields below and is held across settle, turn and Tell.
	mu   sync.Mutex
	next int       // the number the next piece started will be given
	head int       // the oldest piece not yet settled
	done map[int]T // finished pieces waiting on the ones before them

	wg sync.WaitGroup
}

// NewLane returns a lane that keeps at most slots pieces in hand, weighing
// no more than budget between them (see Gate), and calls settle once for
// each piece, in the order the pieces were started.
func NewLane[T any](slots int, budget int64, settle func(seq int, result T)) *Lane[T] {
	return &Lane[T]{
		gate:   NewGate(slots, budget),
		settle: settle,
		done:   map[int]T{},
	}
}

// OnTurn sets a function to be called when the oldest piece in hand changes:
// after one or more pieces have been settled, with the number of the piece
// that is now the oldest still running. It is not called when nothing is
// left running. Set it before the first piece is started.
func (l *Lane[T]) OnTurn(fn func(head int)) { l.turn = fn }

// Go starts a piece of the given weight on a goroutine of its own, once the
// gate has room for it, and returns the number it was given: 0 for the first
// piece started, 1 for the next. work is handed the same number.
//
// It blocks until the piece is admitted, which is what paces the caller. If
// ctx ends first nothing is started, no number is used up, and the error is
// ctx's.
func (l *Lane[T]) Go(ctx context.Context, weight int64, work func(seq int) T) (int, error) {
	leave, err := l.gate.Enter(ctx, weight)
	if err != nil {
		return -1, err
	}
	seq := l.take()
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		result := work(seq)
		// Recorded before the gate is let go of, so that a gate with
		// nothing in hand means every piece started has been settled —
		// which is what Alone counts on.
		l.finish(seq, result)
		leave()
	}()
	return seq, nil
}

// Alone runs a piece on the calling goroutine with the lane to itself: it
// waits for every piece in hand to finish and be settled, runs work, and
// settles it before returning. It is for the piece that cannot share — one
// that is itself as much work as the lane allows, or that uses something
// only one piece may use at a time.
func (l *Lane[T]) Alone(ctx context.Context, work func(seq int) T) (int, error) {
	leave, err := l.gate.EnterAlone(ctx)
	if err != nil {
		return -1, err
	}
	seq := l.take()
	result := work(seq)
	l.finish(seq, result)
	leave()
	return seq, nil
}

// Done records a piece whose result is already known — one that needed no
// work, or could not be started — so that it is settled in its place among
// the others rather than ahead of them. It never blocks on the gate.
func (l *Lane[T]) Done(result T) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	seq := l.next
	l.next++
	l.finishLocked(seq, result)
	return seq
}

// Tell runs fn, saying whether seq is the oldest piece not yet settled. It
// is how a piece reports on itself while it runs: every piece may keep its
// own state up to date through it, and the one that is the head may say so
// to whoever is watching, so that a watcher follows one piece at a time, in
// order, instead of all of them at once.
//
// seq may be the number of a piece not started yet — the one the caller is
// about to start — which is the head exactly when nothing is in hand.
func (l *Lane[T]) Tell(seq int, fn func(head bool)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fn(seq == l.head)
}

// Wait returns once every piece started has finished and been settled.
func (l *Lane[T]) Wait() { l.wg.Wait() }

// Slots and Budget are the gate's bounds.
func (l *Lane[T]) Slots() int    { return l.gate.Slots() }
func (l *Lane[T]) Budget() int64 { return l.gate.Budget() }

func (l *Lane[T]) take() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	seq := l.next
	l.next++
	return seq
}

func (l *Lane[T]) finish(seq int, result T) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.finishLocked(seq, result)
}

// finishLocked records one result and settles every piece that is now at the
// front with nothing unfinished before it.
func (l *Lane[T]) finishLocked(seq int, result T) {
	l.done[seq] = result
	settled := false
	for {
		r, ok := l.done[l.head]
		if !ok {
			break
		}
		delete(l.done, l.head)
		l.settle(l.head, r)
		l.head++
		settled = true
	}
	if settled && l.turn != nil && l.head < l.next {
		l.turn(l.head)
	}
}
