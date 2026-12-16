// Package abreast runs pieces of work a few at a time.
//
// It is what stands between "one file after another" and "every file at
// once" for a job made of many pieces — a folder being imported, an archive
// being unpacked. One after another leaves a machine and its links idle
// while each small piece waits on a round trip; every one at once is as much
// memory, as many open requests and as much spooled to disk as the job is
// large. A Gate bounds how many are in hand and how much they weigh between
// them, and a Lane runs work through a Gate and hands the results back in
// the order the work was started, so that the job reads, afterwards, exactly
// as it would have run one piece at a time.
//
// Nothing here knows what a piece is. The package holds no vault, no file
// and no network, which is what lets its ordering and its bounds be tested
// on their own.
package abreast

import (
	"context"
	"sync"
)

// Gate admits pieces of work under two bounds at once: no more than a number
// of them in hand, and no more than a weight between them.
//
// The weight is whatever the caller is short of — bytes, for work that holds
// its piece in memory or on disk while it has it. A piece heavier than the
// whole budget is not refused: it is admitted with the gate to itself, which
// is the one-at-a-time behaviour the caller had before, kept for exactly the
// pieces that need it. Many small pieces go through together, a large one
// goes through alone, and the sizes in between sort themselves out.
//
// Pieces are admitted strictly in the order they asked, so a heavy piece is
// not left waiting while lighter ones that came after it keep slipping past.
//
// A Gate is safe for use by any number of goroutines. The zero value is not
// usable; see NewGate.
type Gate struct {
	mu      sync.Mutex
	slots   int
	budget  int64
	inHand  int
	held    int64
	waiting []*waiter
}

// waiter is one piece asking to be let in.
type waiter struct {
	slots  int
	weight int64
	// ready is closed once the piece is admitted, under the gate's lock.
	ready chan struct{}
	in    bool
}

// NewGate returns a gate that lets slots pieces through at once, weighing no
// more than budget between them. Either below one is taken as one, which is
// a gate that lets a single piece through at a time.
func NewGate(slots int, budget int64) *Gate {
	if slots < 1 {
		slots = 1
	}
	if budget < 1 {
		budget = 1
	}
	return &Gate{slots: slots, budget: budget}
}

// Slots is how many pieces the gate lets through at once.
func (g *Gate) Slots() int { return g.slots }

// Budget is the weight the pieces in hand may come to between them.
func (g *Gate) Budget() int64 { return g.budget }

// Enter waits until a piece of the given weight may go through, and returns
// the function that says it has finished. leave must be called exactly when
// the piece is done with what the weight stood for; calling it again does
// nothing.
//
// A negative weight is taken as none, and one over the budget as the whole
// budget. Enter gives up with ctx's error if ctx ends first, having taken
// nothing.
func (g *Gate) Enter(ctx context.Context, weight int64) (leave func(), err error) {
	if weight < 0 {
		weight = 0
	}
	if weight > g.budget {
		weight = g.budget
	}
	return g.enter(ctx, &waiter{slots: 1, weight: weight})
}

// EnterAlone waits until nothing else is in hand and takes the whole gate,
// for a piece that cannot share it: nothing else is admitted until it
// leaves.
func (g *Gate) EnterAlone(ctx context.Context) (leave func(), err error) {
	return g.enter(ctx, &waiter{slots: g.slots, weight: g.budget})
}

func (g *Gate) enter(ctx context.Context, w *waiter) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w.ready = make(chan struct{})

	g.mu.Lock()
	g.waiting = append(g.waiting, w)
	g.admitLocked()
	g.mu.Unlock()

	select {
	case <-w.ready:
	case <-ctx.Done():
		g.mu.Lock()
		if !w.in {
			// Still in the queue: step out of it, and let whoever was
			// behind this piece be looked at again.
			for i, other := range g.waiting {
				if other == w {
					g.waiting = append(g.waiting[:i], g.waiting[i+1:]...)
					break
				}
			}
			g.admitLocked()
			g.mu.Unlock()
			return nil, ctx.Err()
		}
		// Admitted in the same instant the context ended. The piece is
		// not going to run, so what it was given goes straight back.
		g.releaseLocked(w)
		g.mu.Unlock()
		return nil, ctx.Err()
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			g.releaseLocked(w)
			g.mu.Unlock()
		})
	}, nil
}

// admitLocked lets in as many pieces from the front of the queue as fit.
// Only the front: a piece that does not fit holds back the ones behind it,
// which is what keeps a heavy piece from waiting for ever.
func (g *Gate) admitLocked() {
	for len(g.waiting) > 0 {
		w := g.waiting[0]
		if g.inHand+w.slots > g.slots || g.held+w.weight > g.budget {
			return
		}
		g.waiting = g.waiting[1:]
		g.inHand += w.slots
		g.held += w.weight
		w.in = true
		close(w.ready)
	}
}

func (g *Gate) releaseLocked(w *waiter) {
	g.inHand -= w.slots
	g.held -= w.weight
	g.admitLocked()
}

// InHand reports how many pieces are through the gate and have not left,
// and what they weigh between them. A piece that entered alone counts as
// every slot.
func (g *Gate) InHand() (pieces int, weight int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.inHand, g.held
}
