package vault

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/provider"
)

// silentAccount is an account that takes an erase and never answers it,
// context or no context — a cloud that has stopped talking, or a dead mount.
type silentAccount struct {
	provider.Provider
	asked   atomic.Int32
	release chan struct{}
}

func (s *silentAccount) Delete(context.Context, string) error {
	s.asked.Add(1)
	<-s.release
	return nil
}

func shortEraseDeadline(t *testing.T) {
	t.Helper()
	was := objectEraseTimeout
	objectEraseTimeout = 50 * time.Millisecond
	t.Cleanup(func() { objectEraseTimeout = was })
}

// An erase the account never answers ends at the deadline, as a part left
// behind, instead of holding the delete at nothing done for good.
func TestAnEraseGivesUpOnAnAccountThatDoesNotAnswer(t *testing.T) {
	shortEraseDeadline(t)
	p := &silentAccount{release: make(chan struct{})}
	t.Cleanup(func() { close(p.release) })

	started := time.Now()
	err := deleteShardObjects(context.Background(), p, "archive", 0, Shard{Key: "k"}, 1)
	if !errors.Is(err, errEraseUnanswered) {
		t.Fatalf("err = %v, want errEraseUnanswered", err)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Fatalf("the erase waited %v on an account that was not answering", took)
	}
}

// A chunked file on such an account is not a deadline per chunk: once the
// account has gone silent the rest are not asked for.
func TestASilentAccountIsNotAskedForEveryChunk(t *testing.T) {
	shortEraseDeadline(t)
	p := &silentAccount{release: make(chan struct{})}
	t.Cleanup(func() { close(p.release) })

	const chunks = 500
	started := time.Now()
	err := deleteShardObjects(context.Background(), p, "archive", chunks, Shard{Part: 1}, 1)
	if !errors.Is(err, errEraseUnanswered) {
		t.Fatalf("err = %v, want errEraseUnanswered", err)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Fatalf("the erase waited %v", took)
	}
	if asked := p.asked.Load(); asked >= chunks {
		t.Errorf("asked for %d of %d chunks after the account went silent", asked, chunks)
	}
}

// A caller that stops of its own accord has not found a silent account, and
// an account's own answer is passed on as it was given.
func TestEraseObjectPassesOnWhatItWasTold(t *testing.T) {
	p := &silentAccount{release: make(chan struct{})}
	t.Cleanup(func() { close(p.release) })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := eraseObject(ctx, p, "k"); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled erase: %v, want context.Canceled", err)
	}

	answered := &silentAccount{release: make(chan struct{})}
	close(answered.release)
	if err := eraseObject(context.Background(), answered, "k"); err != nil {
		t.Errorf("an erase that was answered: %v", err)
	}
}
