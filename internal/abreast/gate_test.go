package abreast

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// settled reports whether done has been closed, giving it a moment to be. A
// test of something that must NOT happen can only ever wait and see.
func settled(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	case <-time.After(30 * time.Millisecond):
		return false
	}
}

// enterAsync calls Enter on a goroutine and reports when it is through.
func enterAsync(t *testing.T, g *Gate, weight int64) (through <-chan struct{}, leave func()) {
	t.Helper()
	ch := make(chan struct{})
	var out func()
	go func() {
		l, err := g.Enter(context.Background(), weight)
		if err != nil {
			t.Errorf("Enter(%d): %v", weight, err)
		}
		out = l
		close(ch)
	}()
	return ch, func() { <-ch; out() }
}

func TestGateLetsThroughOnlySoManyAtOnce(t *testing.T) {
	g := NewGate(3, 1000)
	var leaves []func()
	for i := 0; i < 3; i++ {
		leave, err := g.Enter(context.Background(), 1)
		if err != nil {
			t.Fatalf("Enter %d: %v", i, err)
		}
		leaves = append(leaves, leave)
	}

	through, leaveFourth := enterAsync(t, g, 1)
	if settled(through) {
		t.Fatal("a fourth piece went through a gate of three")
	}
	leaves[0]()
	if !settled(through) {
		t.Fatal("the fourth piece is still waiting after one of the three left")
	}
	if n, _ := g.InHand(); n != 3 {
		t.Fatalf("%d in hand, want 3", n)
	}
	leaveFourth()
	leaves[1]()
	leaves[2]()
	if n, w := g.InHand(); n != 0 || w != 0 {
		t.Fatalf("after everyone left: %d in hand weighing %d", n, w)
	}
}

func TestGateHoldsToItsBudget(t *testing.T) {
	g := NewGate(10, 100)
	a, _ := g.Enter(context.Background(), 60)
	b, _ := g.Enter(context.Background(), 40)

	through, leaveThird := enterAsync(t, g, 1)
	if settled(through) {
		t.Fatal("a piece went through with the budget already spent")
	}
	b()
	if !settled(through) {
		t.Fatal("a piece that now fits is still waiting")
	}
	if _, w := g.InHand(); w != 61 {
		t.Fatalf("in hand weighs %d, want 61", w)
	}
	a()
	leaveThird()
}

// A piece heavier than the whole budget is not turned away, and does not
// share: it is the old one-at-a-time behaviour, for the piece that needs it.
func TestAPieceOverTheBudgetGoesThroughAlone(t *testing.T) {
	g := NewGate(4, 100)
	small, _ := g.Enter(context.Background(), 10)

	big, leaveBig := enterAsync(t, g, 5000)
	if settled(big) {
		t.Fatal("a piece over the budget went through beside another")
	}
	small()
	if !settled(big) {
		t.Fatal("a piece over the budget never goes through")
	}

	next, leaveNext := enterAsync(t, g, 1)
	if settled(next) {
		t.Fatal("a piece went through beside one that took the whole budget")
	}
	leaveBig()
	if !settled(next) {
		t.Fatal("the gate did not reopen after the heavy piece left")
	}
	leaveNext()
}

// The ones behind a heavy piece wait behind it. Letting them past would be
// quicker in the moment and would leave the heavy one waiting for as long as
// light ones kept arriving.
func TestGateAdmitsInTheOrderAsked(t *testing.T) {
	g := NewGate(4, 100)
	first, _ := g.Enter(context.Background(), 50)

	heavy, leaveHeavy := enterAsync(t, g, 100)
	if settled(heavy) {
		t.Fatal("the heavy piece went through with half the budget taken")
	}
	// Would fit beside `first` — and must not jump the heavy piece.
	light, leaveLight := enterAsync(t, g, 10)
	if settled(light) {
		t.Fatal("a light piece jumped the heavy one ahead of it")
	}

	first()
	if !settled(heavy) {
		t.Fatal("the heavy piece is still waiting with the gate empty")
	}
	if settled(light) {
		t.Fatal("the light piece went through beside one holding the whole budget")
	}
	leaveHeavy()
	if !settled(light) {
		t.Fatal("the light piece never went through")
	}
	leaveLight()
}

func TestEnterAloneWaitsForEveryoneAndKeepsEveryoneOut(t *testing.T) {
	g := NewGate(3, 100)
	a, _ := g.Enter(context.Background(), 1)
	b, _ := g.Enter(context.Background(), 1)

	alone := make(chan struct{})
	var leaveAlone func()
	go func() {
		leaveAlone, _ = g.EnterAlone(context.Background())
		close(alone)
	}()
	if settled(alone) {
		t.Fatal("EnterAlone went through with two pieces in hand")
	}
	a()
	if settled(alone) {
		t.Fatal("EnterAlone went through with a piece still in hand")
	}
	b()
	if !settled(alone) {
		t.Fatal("EnterAlone is still waiting on an empty gate")
	}

	// A weightless piece is still a piece.
	other, leaveOther := enterAsync(t, g, 0)
	if settled(other) {
		t.Fatal("a piece went through beside one that entered alone")
	}
	leaveAlone()
	if !settled(other) {
		t.Fatal("the gate did not reopen")
	}
	leaveOther()
}

func TestEnterGivesUpWhenTheContextEnds(t *testing.T) {
	g := NewGate(1, 100)
	held, _ := g.Enter(context.Background(), 1)

	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() {
		_, err := g.Enter(ctx, 1)
		errs <- err
	}()
	// Someone behind the one that is about to give up.
	behind, leaveBehind := enterAsync(t, g, 1)

	cancel()
	select {
	case err := <-errs:
		if err != context.Canceled {
			t.Fatalf("Enter = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Enter did not give up")
	}

	held()
	if !settled(behind) {
		t.Fatal("the piece behind one that gave up was never let through")
	}
	leaveBehind()
	if n, w := g.InHand(); n != 0 || w != 0 {
		t.Fatalf("a piece that gave up left %d in hand weighing %d", n, w)
	}

	if _, err := g.Enter(ctx, 1); err != context.Canceled {
		t.Fatalf("Enter on a context already over = %v, want context.Canceled", err)
	}
}

func TestLeaveTwiceGivesBackOnce(t *testing.T) {
	g := NewGate(2, 100)
	leave, _ := g.Enter(context.Background(), 30)
	other, _ := g.Enter(context.Background(), 30)
	leave()
	leave()
	if n, w := g.InHand(); n != 1 || w != 30 {
		t.Fatalf("after one piece left twice: %d in hand weighing %d, want 1 weighing 30", n, w)
	}
	other()
}

func TestGateBoundsAreNeverBelowOne(t *testing.T) {
	g := NewGate(0, -5)
	if g.Slots() != 1 || g.Budget() != 1 {
		t.Fatalf("NewGate(0, -5) = %d slots, budget %d; want 1 and 1", g.Slots(), g.Budget())
	}
	leave, err := g.Enter(context.Background(), -10)
	if err != nil {
		t.Fatalf("Enter: %v", err)
	}
	leave()
}

// Many goroutines, random weights: the two bounds hold at every instant and
// everything gets through.
func TestGateBoundsHoldUnderLoad(t *testing.T) {
	const slots, budget = 5, 1000
	g := NewGate(slots, budget)

	var inHand, held, worstHand, worstHeld atomic.Int64
	raise := func(worst *atomic.Int64, now int64) {
		for {
			was := worst.Load()
			if now <= was || worst.CompareAndSwap(was, now) {
				return
			}
		}
	}

	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			weight := int64((i*37)%400 + 1)
			leave, err := g.Enter(context.Background(), weight)
			if err != nil {
				t.Errorf("Enter: %v", err)
				return
			}
			raise(&worstHand, inHand.Add(1))
			raise(&worstHeld, held.Add(weight))
			time.Sleep(time.Duration(i%3) * time.Millisecond)
			held.Add(-weight)
			inHand.Add(-1)
			leave()
		}(i)
	}
	wg.Wait()

	if worstHand.Load() > slots {
		t.Errorf("%d pieces were in hand at once through a gate of %d", worstHand.Load(), slots)
	}
	if worstHeld.Load() > budget {
		t.Errorf("pieces weighing %d were in hand at once against a budget of %d", worstHeld.Load(), budget)
	}
	if worstHand.Load() < 2 {
		t.Errorf("nothing ever ran abreast (most at once: %d)", worstHand.Load())
	}
}
