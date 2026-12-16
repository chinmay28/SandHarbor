package abreast

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A lane's whole promise: the results come back in the order the work was
// started, however the work happened to finish.
func TestLaneSettlesInTheOrderStarted(t *testing.T) {
	var order []int
	lane := NewLane(8, 1000, func(seq int, result string) {
		order = append(order, seq)
	})

	// Piece 0 is the slowest and each one after it quicker, so they finish
	// in exactly the wrong order.
	const pieces = 8
	release := make([]chan struct{}, pieces)
	for i := range release {
		release[i] = make(chan struct{})
	}
	for i := 0; i < pieces; i++ {
		seq, err := lane.Go(context.Background(), 1, func(seq int) string {
			<-release[seq]
			return "done"
		})
		if err != nil || seq != i {
			t.Fatalf("Go = %d, %v; want %d", seq, err, i)
		}
	}
	for i := pieces - 1; i >= 0; i-- {
		close(release[i])
		time.Sleep(2 * time.Millisecond)
	}
	lane.Wait()

	if len(order) != pieces {
		t.Fatalf("%d pieces settled, want %d", len(order), pieces)
	}
	for i, seq := range order {
		if seq != i {
			t.Fatalf("settled in the order %v", order)
		}
	}
}

func TestLaneHandsEachResultToItsOwnPiece(t *testing.T) {
	got := map[int]int{}
	lane := NewLane(4, 1000, func(seq, result int) { got[seq] = result })
	for i := 0; i < 50; i++ {
		lane.Go(context.Background(), 1, func(seq int) int {
			time.Sleep(time.Duration(seq%5) * time.Millisecond)
			return seq * seq
		})
	}
	lane.Wait()
	for i := 0; i < 50; i++ {
		if got[i] != i*i {
			t.Fatalf("piece %d settled with %d, want %d", i, got[i], i*i)
		}
	}
}

// settle shares state with no lock of its own, which is only sound if it is
// never run twice at once. The race detector is the second witness here.
func TestSettleIsNeverRunTwiceAtOnce(t *testing.T) {
	var inside, overlaps atomic.Int32
	total := 0
	lane := NewLane(16, 1000, func(seq, result int) {
		if inside.Add(1) > 1 {
			overlaps.Add(1)
		}
		total += result
		time.Sleep(50 * time.Microsecond)
		inside.Add(-1)
	})
	for i := 0; i < 300; i++ {
		if i%7 == 0 {
			lane.Done(1)
			continue
		}
		lane.Go(context.Background(), 1, func(int) int { return 1 })
	}
	lane.Wait()
	if overlaps.Load() != 0 {
		t.Fatalf("settle overlapped itself %d times", overlaps.Load())
	}
	if total != 300 {
		t.Fatalf("settled %d results, want 300", total)
	}
}

// A piece that needed no work keeps its place: it is not settled ahead of
// the pieces that were started before it and are still running.
func TestDoneWaitsItsTurn(t *testing.T) {
	var order []string
	lane := NewLane(4, 1000, func(seq int, result string) { order = append(order, result) })

	hold := make(chan struct{})
	lane.Go(context.Background(), 1, func(int) string { <-hold; return "worked" })
	if seq := lane.Done("known"); seq != 1 {
		t.Fatalf("Done = %d, want 1", seq)
	}
	lane.Tell(0, func(bool) {
		if len(order) != 0 {
			t.Errorf("settled %v while the first piece was still running", order)
		}
	})

	close(hold)
	lane.Wait()
	if len(order) != 2 || order[0] != "worked" || order[1] != "known" {
		t.Fatalf("settled %v, want [worked known]", order)
	}

	// With nothing ahead of it, a known result is settled on the spot.
	lane.Done("at once")
	if len(order) != 3 || order[2] != "at once" {
		t.Fatalf("settled %v", order)
	}
}

func TestLaneKeepsToItsGate(t *testing.T) {
	const slots = 3
	var running, worst atomic.Int32
	lane := NewLane(slots, 1000, func(int, struct{}) {})
	for i := 0; i < 40; i++ {
		lane.Go(context.Background(), 1, func(int) struct{} {
			now := running.Add(1)
			for {
				was := worst.Load()
				if now <= was || worst.CompareAndSwap(was, now) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			running.Add(-1)
			return struct{}{}
		})
	}
	lane.Wait()
	if worst.Load() > slots {
		t.Fatalf("%d pieces ran at once in a lane of %d", worst.Load(), slots)
	}
	if worst.Load() < 2 {
		t.Fatalf("nothing ran abreast")
	}
	if lane.Slots() != slots || lane.Budget() != 1000 {
		t.Fatalf("lane reports %d slots and a budget of %d", lane.Slots(), lane.Budget())
	}
}

// Alone is for a piece that cannot share. It starts only once everything
// before it has finished AND been settled, and is itself settled before
// Alone returns.
func TestAloneRunsWithTheLaneToItself(t *testing.T) {
	var settledSoFar, running atomic.Int32
	lane := NewLane(4, 1000, func(int, string) { settledSoFar.Add(1) })

	for i := 0; i < 6; i++ {
		lane.Go(context.Background(), 1, func(int) string {
			running.Add(1)
			time.Sleep(3 * time.Millisecond)
			running.Add(-1)
			return ""
		})
	}

	ran := false
	seq, err := lane.Alone(context.Background(), func(seq int) string {
		ran = true
		if running.Load() != 0 {
			t.Errorf("Alone ran with %d other pieces still running", running.Load())
		}
		if settledSoFar.Load() != 6 {
			t.Errorf("Alone ran with only %d of the 6 pieces before it settled", settledSoFar.Load())
		}
		return ""
	})
	if err != nil || seq != 6 || !ran {
		t.Fatalf("Alone = %d, %v (ran=%v); want piece 6, run", seq, err, ran)
	}
	if settledSoFar.Load() != 7 {
		t.Fatalf("Alone returned with %d settled, want its own to make 7", settledSoFar.Load())
	}
}

// While a piece has the lane to itself, nothing started after it runs.
func TestNothingRunsBesideAPieceThatIsAlone(t *testing.T) {
	lane := NewLane(4, 1000, func(int, string) {})
	inside := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		lane.Alone(context.Background(), func(int) string {
			close(inside)
			<-release
			return ""
		})
		close(finished)
	}()
	<-inside

	// The lane is for one goroutine to hand work out on; the gate under it
	// is what is being asked the question here.
	through := make(chan struct{})
	go func() {
		leave, err := lane.gate.Enter(context.Background(), 0)
		if err == nil {
			leave()
		}
		close(through)
	}()
	if settled(through) {
		t.Fatal("a piece went through while another had the lane to itself")
	}
	close(release)
	<-finished
	if !settled(through) {
		t.Fatal("the lane did not reopen after the piece that had it alone")
	}
}

func TestGoGivesUpWithoutUsingANumber(t *testing.T) {
	var order []int
	lane := NewLane(1, 1000, func(seq int, _ string) { order = append(order, seq) })

	hold := make(chan struct{})
	lane.Go(context.Background(), 1, func(int) string { <-hold; return "" })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	if seq, err := lane.Go(ctx, 1, func(int) string { ran = true; return "" }); !errors.Is(err, context.Canceled) || seq != -1 {
		t.Fatalf("Go on a context that is over = %d, %v", seq, err)
	}
	if _, err := lane.Alone(ctx, func(int) string { ran = true; return "" }); !errors.Is(err, context.Canceled) {
		t.Fatalf("Alone on a context that is over = %v", err)
	}

	close(hold)
	seq, err := lane.Go(context.Background(), 1, func(int) string { return "" })
	if err != nil || seq != 1 {
		t.Fatalf("the piece after two that gave up was numbered %d (%v), want 1", seq, err)
	}
	lane.Wait()
	if ran {
		t.Fatal("work ran for a piece that was never admitted")
	}
	if len(order) != 2 || order[0] != 0 || order[1] != 1 {
		t.Fatalf("settled %v, want [0 1]", order)
	}
}

// Tell is how a watcher is shown one piece at a time: only the oldest piece
// still unsettled is the head, and the turn passes down the line as pieces
// are settled.
func TestTellNamesTheOldestUnsettledPieceAsTheHead(t *testing.T) {
	lane := NewLane(4, 1000, func(int, string) {})
	var mu sync.Mutex
	var turns []int
	lane.OnTurn(func(head int) {
		mu.Lock()
		turns = append(turns, head)
		mu.Unlock()
	})

	isHead := func(seq int) bool {
		var head bool
		lane.Tell(seq, func(h bool) { head = h })
		return head
	}

	// Nothing started: the piece about to be is the head.
	if !isHead(0) || isHead(1) {
		t.Fatal("before anything is started, piece 0 should be the head and no other")
	}

	release := make([]chan struct{}, 3)
	for i := range release {
		release[i] = make(chan struct{})
		lane.Go(context.Background(), 1, func(seq int) string { <-release[seq]; return "" })
	}
	if !isHead(0) || isHead(1) || isHead(2) {
		t.Fatal("with three running, only piece 0 should be the head")
	}

	// The middle one finishing changes nothing: 0 is still unsettled.
	close(release[1])
	time.Sleep(10 * time.Millisecond)
	if !isHead(0) || isHead(1) {
		t.Fatal("a later piece finishing must not take the head from an earlier one")
	}

	// 0 finishing settles 0 and 1 together, and the turn passes to 2 — once.
	close(release[0])
	deadline := time.Now().Add(2 * time.Second)
	for !isHead(2) {
		if time.Now().After(deadline) {
			t.Fatal("the head never passed to piece 2")
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	got := append([]int(nil), turns...)
	mu.Unlock()
	if len(got) != 1 || got[0] != 2 {
		t.Fatalf("turns = %v, want one turn, to piece 2", got)
	}

	// The last one out leaves nobody to take a turn.
	close(release[2])
	lane.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(turns) != 1 {
		t.Fatalf("turns = %v: a turn was called with nothing left running", turns)
	}
}

// What a piece says about itself and what settle does are never interleaved,
// so a job can keep a plain map of where each piece has got to.
func TestTellAndSettleShareStateWithoutALock(t *testing.T) {
	state := map[int]int{}
	lane := NewLane(8, 1000, func(seq int, _ struct{}) { delete(state, seq) })
	for i := 0; i < 200; i++ {
		lane.Go(context.Background(), 1, func(seq int) struct{} {
			for step := 0; step < 5; step++ {
				lane.Tell(seq, func(bool) { state[seq] = step })
			}
			return struct{}{}
		})
	}
	lane.Wait()
	if len(state) != 0 {
		t.Fatalf("%d pieces left their state behind", len(state))
	}
}

// A lane of one is the one-at-a-time job it replaces.
func TestALaneOfOneRunsOneAtATime(t *testing.T) {
	var running, worst atomic.Int32
	var order []int
	lane := NewLane(1, 1, func(seq int, _ struct{}) { order = append(order, seq) })
	for i := 0; i < 20; i++ {
		lane.Go(context.Background(), 1<<40, func(int) struct{} {
			if now := running.Add(1); now > worst.Load() {
				worst.Store(now)
			}
			time.Sleep(200 * time.Microsecond)
			running.Add(-1)
			return struct{}{}
		})
	}
	lane.Wait()
	if worst.Load() != 1 {
		t.Fatalf("%d ran at once in a lane of one", worst.Load())
	}
	for i, seq := range order {
		if seq != i {
			t.Fatalf("settled %v", order)
		}
	}
}
