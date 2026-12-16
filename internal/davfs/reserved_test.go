package davfs

import (
	"io"
	"testing"
	"time"
)

// clockAt returns a set of held names whose clock the test moves by hand.
func clockAt(start time.Time) (*reservations, *time.Time) {
	now := start
	r := newReservations()
	r.now = func() time.Time { return now }
	return r, &now
}

func TestReservationHoldsANameUntilReleased(t *testing.T) {
	r := newReservations()
	if r.held("/a.jpg") {
		t.Fatal("a name nobody claimed is held")
	}
	r.hold("/a.jpg")
	if !r.held("/a.jpg") {
		t.Fatal("a claimed name is not held")
	}
	if !r.release("/a.jpg") {
		t.Fatal("release of a held name reported nothing was held")
	}
	if r.held("/a.jpg") {
		t.Fatal("a released name is still held")
	}
	if r.release("/a.jpg") {
		t.Fatal("release of a name already let go reported it was held")
	}
}

func TestReservationKeepsTheTimeItWasFirstClaimed(t *testing.T) {
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	r, now := clockAt(start)

	r.hold("/a.jpg")
	*now = start.Add(time.Hour)
	r.hold("/a.jpg")

	at, held := r.heldAt("/a.jpg")
	if !held || !at.Equal(start) {
		t.Fatalf("held since %v (held=%v), want the first claim at %v", at, held, start)
	}
}

func TestReservationRunsOut(t *testing.T) {
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	r, now := clockAt(start)

	r.hold("/old.jpg")
	*now = start.Add(reservationLife - time.Minute)
	r.hold("/new.jpg")
	if !r.held("/old.jpg") {
		t.Fatal("a name was dropped before its time was up")
	}

	*now = start.Add(reservationLife + time.Minute)
	if r.held("/old.jpg") {
		t.Fatal("a name outlived reservationLife")
	}
	if !r.held("/new.jpg") {
		t.Fatal("a younger name went with the old one")
	}
	if got := r.in("/"); len(got) != 1 || got[0].Name() != "new.jpg" {
		t.Fatalf("held in / = %v, want only new.jpg", got)
	}
}

func TestReservationsListOnlyWhatIsDirectlyInAFolder(t *testing.T) {
	r := newReservations()
	for _, name := range []string{"/b.jpg", "/a.jpg", "/Trip/c.jpg", "/Trip/Day 1/d.jpg", "/Tripod.jpg"} {
		r.hold(name)
	}

	names := func(dir string) []string {
		var out []string
		for _, info := range r.in(dir) {
			out = append(out, info.Name())
		}
		return out
	}
	if got := names("/"); !sameStrings(got, []string{"Tripod.jpg", "a.jpg", "b.jpg"}) {
		t.Fatalf("held in / = %v", got)
	}
	if got := names("/Trip"); !sameStrings(got, []string{"c.jpg"}) {
		t.Fatalf("held in /Trip = %v", got)
	}
	if got := names("/Trip/Day 1"); !sameStrings(got, []string{"d.jpg"}) {
		t.Fatalf("held in /Trip/Day 1 = %v", got)
	}
	if got := names("/Nowhere"); len(got) != 0 {
		t.Fatalf("held in a folder with nothing = %v", got)
	}
}

func TestReleaseUnderTakesAFolderAndNothingBesideIt(t *testing.T) {
	r := newReservations()
	for _, name := range []string{"/Trip", "/Trip/c.jpg", "/Trip/Day 1/d.jpg", "/Tripod.jpg", "/a.jpg"} {
		r.hold(name)
	}
	r.releaseUnder("/Trip")

	for _, gone := range []string{"/Trip", "/Trip/c.jpg", "/Trip/Day 1/d.jpg"} {
		if r.held(gone) {
			t.Errorf("%s is still held", gone)
		}
	}
	for _, kept := range []string{"/Tripod.jpg", "/a.jpg"} {
		if !r.held(kept) {
			t.Errorf("%s was let go with a folder it is not in", kept)
		}
	}
}

func TestMoveCarriesTheNameAndItsTime(t *testing.T) {
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	r, now := clockAt(start)
	r.hold("/a.tmp")
	*now = start.Add(time.Minute)

	if !r.move("/a.tmp", "/a.jpg") {
		t.Fatal("move of a held name reported nothing to carry")
	}
	if r.held("/a.tmp") {
		t.Fatal("the old name is still held")
	}
	if at, held := r.heldAt("/a.jpg"); !held || !at.Equal(start) {
		t.Fatalf("the new name is held since %v (held=%v), want %v", at, held, start)
	}
	if r.move("/never.tmp", "/b.jpg") || r.held("/b.jpg") {
		t.Fatal("move of a name nobody held made one")
	}
}

func TestReservedFileIsAnEmptyFile(t *testing.T) {
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.FixedZone("x", 3600))
	f := newReservedFile("/Trip/a.jpg", at)

	info, err := f.Stat()
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Name() != "a.jpg" || info.Size() != 0 || info.IsDir() || !info.ModTime().Equal(at) {
		t.Fatalf("info = %q size %d dir %v at %v", info.Name(), info.Size(), info.IsDir(), info.ModTime())
	}
	if n, err := f.Read(make([]byte, 8)); n != 0 || err != io.EOF {
		t.Fatalf("Read = %d, %v, want 0, EOF", n, err)
	}
	if _, err := f.Write([]byte("x")); err == nil {
		t.Fatal("a held name took bytes; they would have gone nowhere")
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
