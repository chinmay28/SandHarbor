package davfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// spools hands out temporary files the way the vault does, and counts how
// many are still on the disk.
type spools struct {
	t    *testing.T
	live atomic.Int64
}

func (s *spools) new() (*os.File, func(), error) {
	f, err := os.CreateTemp(s.t.TempDir(), "part-*")
	if err != nil {
		return nil, nil, err
	}
	s.live.Add(1)
	return f, func() {
		f.Close()
		os.Remove(f.Name())
		s.live.Add(-1)
	}, nil
}

// send writes one part and fails the test if it is refused.
func send(t *testing.T, u *partUploads, sp *spools, path string, start int64, part []byte, total int64) int64 {
	t.Helper()
	received, err := u.write(path, start, int64(len(part)), total, bytes.NewReader(part), sp.new)
	if err != nil {
		t.Fatalf("part at %d: %v", start, err)
	}
	return received
}

// keep is a store that copies the spool out, standing in for the vault.
func keep(into *[]byte) func(context.Context, *os.File, int64) error {
	return func(_ context.Context, spool *os.File, size int64) error {
		if _, err := spool.Seek(0, io.SeekStart); err != nil {
			return err
		}
		data, err := io.ReadAll(spool)
		if int64(len(data)) != size {
			return errors.New("the spool is not the size it was said to be")
		}
		*into = data
		return err
	}
}

func TestPartsArePutBackTogetherInOrder(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	body := payload(10_000)

	if got := send(t, u, sp, "/film.mkv", 0, body[:4000], 10_000); got != 4000 {
		t.Fatalf("after the first part: %d, want 4000", got)
	}
	if got := send(t, u, sp, "/film.mkv", 4000, body[4000:8000], 10_000); got != 8000 {
		t.Fatalf("after the second part: %d, want 8000", got)
	}
	if received, total, storing, ok := u.progress("/film.mkv"); !ok || received != 8000 || total != 10_000 || storing {
		t.Fatalf("progress = %d of %d, storing %v, ok %v", received, total, storing, ok)
	}
	send(t, u, sp, "/film.mkv", 8000, body[8000:], 10_000)

	var got []byte
	stored, err := u.finish(context.Background(), "/film.mkv", 10_000, time.Second, keep(&got))
	if err != nil || !stored {
		t.Fatalf("finish = %v, %v", stored, err)
	}
	if !bytes.Equal(got, body) {
		t.Error("the file did not come out as its parts went in")
	}
	if u.count() != 0 || sp.live.Load() != 0 {
		t.Errorf("a stored upload left %d open and %d spools", u.count(), sp.live.Load())
	}
}

// A part that does not start where the file has got to is refused and
// nothing of it written — and the refusal says where the file has got to,
// which is how a sender that lost an answer finds its place.
func TestAPartOutOfPlaceIsRefusedWithWhereTheFileIs(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	send(t, u, sp, "/a", 0, payload(100), -1)

	for _, start := range []int64{50, 100 + 1, 500} {
		received, err := u.write("/a", start, 10, -1, bytes.NewReader(payload(10)), sp.new)
		var misplaced *errPartOffset
		if !errors.As(err, &misplaced) || misplaced.Received != 100 || received != 100 {
			t.Errorf("a part at %d: %d, %v — want refused at 100", start, received, err)
		}
	}

	// And a part for a path nothing is arriving at starts at 0 or not at all.
	received, err := u.write("/b", 100, 10, -1, bytes.NewReader(payload(10)), sp.new)
	var misplaced *errPartOffset
	if !errors.As(err, &misplaced) || received != 0 {
		t.Errorf("a later part of a file never begun: %d, %v", received, err)
	}
	if sp.live.Load() != 1 {
		t.Errorf("%d spools, want only /a's", sp.live.Load())
	}
}

// A part cut short is taken back off: what is here is always whole parts.
func TestAPartCutShortIsDiscardedWhole(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	body := payload(3000)
	send(t, u, sp, "/a", 0, body[:1000], 3000)

	// 1000 bytes promised, 400 delivered.
	received, err := u.write("/a", 1000, 1000, 3000, bytes.NewReader(body[1000:1400]), sp.new)
	if !errors.Is(err, errPartShort) || received != 1000 {
		t.Fatalf("a short part: %d, %v — want discarded, still at 1000", received, err)
	}
	// And one that runs past what it said.
	received, err = u.write("/a", 1000, 1000, 3000, bytes.NewReader(body[1000:2001]), sp.new)
	if !errors.Is(err, errPartTooLong) || received != 1000 {
		t.Fatalf("a long part: %d, %v — want discarded, still at 1000", received, err)
	}

	send(t, u, sp, "/a", 1000, body[1000:2000], 3000)
	send(t, u, sp, "/a", 2000, body[2000:], 3000)
	var got []byte
	if stored, err := u.finish(context.Background(), "/a", 3000, time.Second, keep(&got)); err != nil || !stored {
		t.Fatalf("finish = %v, %v", stored, err)
	}
	if !bytes.Equal(got, body) {
		t.Error("a discarded part left something of itself in the file")
	}
}

// A part at 0 is the file begun again, whatever had arrived.
func TestAPartAtZeroStartsTheFileAgain(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	send(t, u, sp, "/a", 0, []byte("the first attempt"), -1)
	send(t, u, sp, "/a", 0, []byte("second"), -1)

	if sp.live.Load() != 1 {
		t.Errorf("%d spools on disk, want the one in use", sp.live.Load())
	}
	var got []byte
	if stored, err := u.finish(context.Background(), "/a", 6, time.Second, keep(&got)); err != nil || !stored {
		t.Fatalf("finish = %v, %v", stored, err)
	}
	if string(got) != "second" {
		t.Errorf("stored %q, want only the second attempt", got)
	}
}

func TestAFileIsNotFinishedBeforeItIsAllHere(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	send(t, u, sp, "/a", 0, payload(100), -1)

	var got []byte
	stored, err := u.finish(context.Background(), "/a", 300, time.Second, keep(&got))
	var misplaced *errPartOffset
	if stored || !errors.As(err, &misplaced) || misplaced.Received != 100 {
		t.Fatalf("finish at 300 with 100 here = %v, %v", stored, err)
	}
	if got != nil {
		t.Error("a file that was not all here was stored")
	}
}

// The length a file was said to have cannot change under it.
func TestTheLengthCannotChange(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	send(t, u, sp, "/a", 0, payload(100), 1000)
	if _, err := u.write("/a", 100, 100, 2000, bytes.NewReader(payload(100)), sp.new); !errors.Is(err, errPartTotalChanged) {
		t.Errorf("a part giving another length: %v", err)
	}
	// One that had not said may say once.
	send(t, u, sp, "/b", 0, payload(100), -1)
	send(t, u, sp, "/b", 100, payload(100), 200)
}

// The storing outlives the request that began it: a sender that stops waiting
// is told the file is still being stored, and asking again joins the same
// storing rather than starting another.
func TestStoringCarriesOnWhenTheSenderStopsWaiting(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	send(t, u, sp, "/a", 0, payload(100), 100)

	release := make(chan struct{})
	var runs atomic.Int64
	slow := func(context.Context, *os.File, int64) error {
		runs.Add(1)
		<-release
		return nil
	}

	stored, err := u.finish(context.Background(), "/a", 100, 10*time.Millisecond, slow)
	if stored || err != nil {
		t.Fatalf("finish = %v, %v — want still storing", stored, err)
	}
	if _, _, storing, ok := u.progress("/a"); !ok || !storing {
		t.Fatal("the upload does not say it is being stored")
	}
	if u.storing.Load() != 1 {
		t.Errorf("storing = %d, want 1", u.storing.Load())
	}

	// A part sent meanwhile — the sender starting over — is refused: it is
	// all here.
	received, err := u.write("/a", 0, 10, 100, bytes.NewReader(payload(10)), sp.new)
	var misplaced *errPartOffset
	if !errors.As(err, &misplaced) || received != 100 {
		t.Errorf("a part while storing: %d, %v", received, err)
	}

	close(release)
	stored, err = u.finish(context.Background(), "/a", 100, time.Second, slow)
	if !stored || err != nil {
		t.Fatalf("asking again = %v, %v", stored, err)
	}
	if runs.Load() != 1 {
		t.Errorf("stored %d times, want once", runs.Load())
	}
	if u.count() != 0 || sp.live.Load() != 0 || u.storing.Load() != 0 {
		t.Errorf("left %d open, %d spools, %d storing", u.count(), sp.live.Load(), u.storing.Load())
	}
}

// A storing that fails leaves the upload whole, and asking again tries again.
func TestAFailedStoringCanBeTriedAgain(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	body := payload(500)
	send(t, u, sp, "/a", 0, body, 500)

	failing := func(context.Context, *os.File, int64) error { return errors.New("an account is not answering") }
	stored, err := u.finish(context.Background(), "/a", 500, time.Second, failing)
	if stored || err == nil || !strings.Contains(err.Error(), "not answering") {
		t.Fatalf("finish = %v, %v", stored, err)
	}
	if received, _, storing, ok := u.progress("/a"); !ok || received != 500 || storing {
		t.Fatalf("after a failed storing: %d, storing %v, ok %v", received, storing, ok)
	}

	var got []byte
	if stored, err := u.finish(context.Background(), "/a", 500, time.Second, keep(&got)); !stored || err != nil {
		t.Fatalf("trying again = %v, %v", stored, err)
	}
	if !bytes.Equal(got, body) {
		t.Error("the second storing did not store the file")
	}
}

func TestAbortRemovesWhatHadArrived(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	send(t, u, sp, "/a", 0, payload(100), -1)

	if !u.abort("/a") {
		t.Fatal("abort found nothing")
	}
	if u.abort("/a") {
		t.Error("abort found it twice")
	}
	if _, _, _, ok := u.progress("/a"); ok || sp.live.Load() != 0 {
		t.Errorf("after abort: ok %v, %d spools", ok, sp.live.Load())
	}
}

// Stopping everything stops a storing under way too, and its spool goes once
// the storing has let go of it.
func TestStopAllStopsAStoringUnderWay(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	send(t, u, sp, "/storing", 0, payload(100), 100)
	send(t, u, sp, "/arriving", 0, payload(100), 1000)

	stopped := make(chan struct{})
	untilStopped := func(ctx context.Context, _ *os.File, _ int64) error {
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	}
	if stored, err := u.finish(context.Background(), "/storing", 100, 10*time.Millisecond, untilStopped); stored || err != nil {
		t.Fatalf("finish = %v, %v", stored, err)
	}

	u.stopAll()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the storing was not told to stop")
	}
	deadline := time.Now().Add(5 * time.Second)
	for (sp.live.Load() != 0 || u.storing.Load() != 0) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if sp.live.Load() != 0 || u.storing.Load() != 0 || u.count() != 0 {
		t.Errorf("after stopAll: %d spools, %d storing, %d open", sp.live.Load(), u.storing.Load(), u.count())
	}
}

// An upload nobody has sent to for too long is given up on — but not one that
// is being stored, however long that takes.
func TestIdleUploadsAreSweptAndStoringOnesAreNot(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	now := time.Unix(1_700_000_000, 0)
	u.now = func() time.Time { return now }

	send(t, u, sp, "/abandoned", 0, payload(100), 1000)
	send(t, u, sp, "/storing", 0, payload(100), 100)
	release := make(chan struct{})
	slow := func(context.Context, *os.File, int64) error { <-release; return nil }
	if stored, err := u.finish(context.Background(), "/storing", 100, 10*time.Millisecond, slow); stored || err != nil {
		t.Fatalf("finish = %v, %v", stored, err)
	}

	now = now.Add(partUploadIdle + time.Minute)
	u.sweep()
	if _, _, _, ok := u.progress("/abandoned"); ok {
		t.Error("an abandoned upload outlived the sweep")
	}
	if _, _, storing, ok := u.progress("/storing"); !ok || !storing {
		t.Error("the sweep took an upload that was being stored")
	}

	close(release)
	if stored, err := u.finish(context.Background(), "/storing", 100, 5*time.Second, slow); !stored || err != nil {
		t.Fatalf("the storing = %v, %v", stored, err)
	}
	if sp.live.Load() != 0 {
		t.Errorf("%d spools left", sp.live.Load())
	}
}

func TestOnlySoManyFilesArriveAtOnce(t *testing.T) {
	u, sp := newPartUploads(), &spools{t: t}
	for i := 0; i < maxOpenPartUploads; i++ {
		send(t, u, sp, "/"+string(rune('a'+i)), 0, payload(10), -1)
	}
	if _, err := u.write("/one-more", 0, 10, -1, bytes.NewReader(payload(10)), sp.new); !errors.Is(err, errTooManyPartUploads) {
		t.Fatalf("one more than the ceiling: %v", err)
	}
	if sp.live.Load() != maxOpenPartUploads {
		t.Errorf("%d spools, want %d: a refused upload made one", sp.live.Load(), maxOpenPartUploads)
	}
	// Beginning one of them again is not one more.
	send(t, u, sp, "/a", 0, payload(10), -1)
}
