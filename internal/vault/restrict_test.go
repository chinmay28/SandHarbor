package vault

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

const restrictPassword = "only for the grown-ups"

// fakeClock is a clock a test moves by hand.
type fakeClock struct{ at time.Time }

func (c *fakeClock) now() time.Time          { return c.at }
func (c *fakeClock) advance(d time.Duration) { c.at = c.at.Add(d) }

// restrictedVault is a vault whose files are chunked small (so a read can be
// interrupted between chunks), with a password set for restricted files and
// a clock the test drives.
func restrictedVault(t *testing.T) (*Vault, *fakeClock) {
	t.Helper()
	v, _ := chunkedVault(t, 3, 1024)
	clock := &fakeClock{at: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)}
	v.restrict.now = clock.now
	if err := v.SetRestrictionPassword("", restrictPassword); err != nil {
		t.Fatalf("SetRestrictionPassword: %v", err)
	}
	return v, clock
}

func mark(t *testing.T, v *Vault, target string, on bool) RestrictMark {
	t.Helper()
	got, err := v.SetRestricted(MainScope, target, on)
	if err != nil {
		t.Fatalf("SetRestricted(%s, %v): %v", target, on, err)
	}
	return got
}

func openRestricted(t *testing.T, v *Vault, idle time.Duration) {
	t.Helper()
	if _, err := v.OpenRestricted(restrictPassword, idle); err != nil {
		t.Fatalf("OpenRestricted: %v", err)
	}
}

func wantRestricted(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, ErrRestricted) {
		t.Fatalf("%s: want ErrRestricted, got %v", what, err)
	}
}

func readAll(t *testing.T, v *Vault, id string) []byte {
	t.Helper()
	body, _, err := v.OpenReadSeeker(t.Context(), id)
	if err != nil {
		t.Fatalf("OpenReadSeeker: %v", err)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("reading: %v", err)
	}
	return data
}

// ---------------------------------------------------------------------------
// The gate on its own
// ---------------------------------------------------------------------------

func TestRestrictGateIsClosedUntilOpened(t *testing.T) {
	var g restrictGate
	if g.admit() || g.isOpen() {
		t.Fatal("the zero gate must be closed")
	}
}

func TestRestrictGateClosesAfterIdleAndUseKeepsItOpen(t *testing.T) {
	clock := &fakeClock{at: time.Unix(1000, 0)}
	g := restrictGate{now: clock.now}
	g.open(10 * time.Minute)

	clock.advance(9 * time.Minute)
	if !g.admit() {
		t.Fatal("open 9 minutes into a 10-minute idle")
	}
	// The admit moved the deadline: another 9 minutes is still inside it.
	clock.advance(9 * time.Minute)
	if !g.isOpen() {
		t.Fatal("a use should have kept it open")
	}
	// Asking the state is not use.
	clock.advance(2 * time.Minute)
	if g.isOpen() || g.admit() {
		t.Fatal("ten minutes with no use should have closed it")
	}
}

func TestRestrictGateCloses(t *testing.T) {
	var g restrictGate
	g.open(time.Hour)
	g.close()
	if g.admit() {
		t.Fatal("closed gate admitted")
	}
}

// ---------------------------------------------------------------------------
// Which files are restricted: the index on its own
// ---------------------------------------------------------------------------

func TestRestrictingFolderFindsNearestMarkAbove(t *testing.T) {
	m := newManifest()
	m.RestrictedFolders = map[string]bool{"/a": true}
	for dir, want := range map[string]string{"/a": "/a", "/a/b/c": "/a", "/ab": "", "/": "", "/b": ""} {
		got, ok := m.restrictingFolder(dir)
		if got != want || ok != (want != "") {
			t.Errorf("restrictingFolder(%q) = %q, %v; want %q", dir, got, ok, want)
		}
	}
}

func TestInheritRestrictionMarksFilesUnderMarkedFolders(t *testing.T) {
	m := newManifest()
	m.RestrictedFolders = map[string]bool{"/p": true}
	in := &Entry{ID: "1", Dir: "/p/q", Name: "x"}
	out := &Entry{ID: "2", Dir: "/r", Name: "y"}
	m.Entries = []*Entry{in, out}

	if n := m.inheritRestriction(); n != 1 {
		t.Fatalf("marked %d, want 1", n)
	}
	if !in.Restricted || out.Restricted {
		t.Fatalf("in=%v out=%v", in.Restricted, out.Restricted)
	}
}

func TestMovingAFolderOutOfARestrictedOneKeepsItRestricted(t *testing.T) {
	m := newManifest()
	m.RestrictedFolders = map[string]bool{"/p": true}
	m.Folders = []string{"/p", "/p/q", "/z"}
	file := &Entry{ID: "1", Dir: "/p/q", Name: "x"}
	m.Entries = []*Entry{file}

	undo := m.moveFolder("/p/q", "/z/q")
	if !m.RestrictedFolders["/z/q"] || !m.RestrictedFolders["/p"] {
		t.Fatalf("marks after move: %v", m.RestrictedFolders)
	}
	if !file.Restricted || file.Dir != "/z/q" {
		t.Fatalf("file after move: %+v", file)
	}

	undo()
	if m.RestrictedFolders["/z/q"] || file.Restricted || file.Dir != "/p/q" {
		t.Fatalf("undo left %v, %+v", m.RestrictedFolders, file)
	}
}

func TestMovingARestrictedFolderCarriesItsMark(t *testing.T) {
	m := newManifest()
	m.RestrictedFolders = map[string]bool{"/p/inner": true}
	m.Folders = []string{"/p", "/p/inner"}

	m.moveFolder("/p", "/renamed")
	if !m.RestrictedFolders["/renamed/inner"] || m.RestrictedFolders["/p/inner"] {
		t.Fatalf("marks after move: %v", m.RestrictedFolders)
	}
	if m.RestrictedFolders["/renamed"] {
		t.Fatal("an unrestricted folder became restricted by moving")
	}
}

func TestDropRestrictedFoldersForgetsTheTree(t *testing.T) {
	m := newManifest()
	m.RestrictedFolders = map[string]bool{"/a": true, "/a/b": true, "/c": true}
	m.dropRestrictedFolders("/a")
	if len(m.RestrictedFolders) != 1 || !m.RestrictedFolders["/c"] {
		t.Fatalf("left %v", m.RestrictedFolders)
	}
}

func TestAddingIntoARestrictedFolderOrOverARestrictedFileRestricts(t *testing.T) {
	m := newManifest()
	m.RestrictedFolders = map[string]bool{"/p": true}
	fresh := &Entry{ID: "1", Dir: "/p", Name: "new"}
	m.add(fresh)
	if !fresh.Restricted {
		t.Fatal("a file stored into a restricted folder should be restricted")
	}

	old := &Entry{ID: "2", Dir: "/", Name: "doc", Restricted: true}
	m.add(old)
	replacement := &Entry{ID: "3", Dir: "/", Name: "doc"}
	m.add(replacement)
	if !replacement.Restricted {
		t.Fatal("replacing a restricted file should keep the path restricted")
	}
}

func TestLaterLockWins(t *testing.T) {
	a := &RestrictionLock{SetAt: time.Unix(10, 0)}
	b := &RestrictionLock{SetAt: time.Unix(20, 0)}
	if laterLock(a, b) != b || laterLock(b, a) != b || laterLock(nil, a) != a || laterLock(a, nil) != a {
		t.Fatal("laterLock picked the wrong one")
	}
}

// ---------------------------------------------------------------------------
// The password
// ---------------------------------------------------------------------------

func TestRestrictionLockVerifies(t *testing.T) {
	lock, err := newRestrictionLock("hunter22", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.verify("hunter22"); err != nil {
		t.Fatalf("right password: %v", err)
	}
	if err := lock.verify("hunter23"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := newRestrictionLock("abc", time.Now()); err == nil {
		t.Fatal("a three-character password was accepted")
	}
}

func TestMarkingNeedsAPasswordSet(t *testing.T) {
	v, _ := chunkedVault(t, 3, 1024)
	putFile(t, v, "/", "a.txt", []byte("a"))
	if _, err := v.SetRestricted(MainScope, "/a.txt", true); !errors.Is(err, ErrNoRestrictionPassword) {
		t.Fatalf("want ErrNoRestrictionPassword, got %v", err)
	}
	if _, err := v.OpenRestricted("anything", 0); !errors.Is(err, ErrNoRestrictionPassword) {
		t.Fatalf("want ErrNoRestrictionPassword, got %v", err)
	}
}

func TestChangingThePasswordNeedsTheCurrentOne(t *testing.T) {
	v, _ := restrictedVault(t)
	if err := v.SetRestrictionPassword("not it", "new password"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("want ErrWrongPassword, got %v", err)
	}
	if err := v.SetRestrictionPassword(restrictPassword, "new password"); err != nil {
		t.Fatalf("change: %v", err)
	}
	if _, err := v.OpenRestricted(restrictPassword, 0); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("old password still opens: %v", err)
	}
	if _, err := v.OpenRestricted("new password", 0); err != nil {
		t.Fatalf("new password: %v", err)
	}
}

func TestRemovingThePasswordRefusesWhileAnythingIsMarked(t *testing.T) {
	v, _ := restrictedVault(t)
	putFile(t, v, "/", "a.txt", []byte("a"))
	mark(t, v, "/a.txt", true)

	if err := v.RemoveRestrictionPassword(restrictPassword); !errors.Is(err, ErrRestrictionsRemain) {
		t.Fatalf("want ErrRestrictionsRemain, got %v", err)
	}
	openRestricted(t, v, 0)
	mark(t, v, "/a.txt", false)
	if err := v.RemoveRestrictionPassword("wrong"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("want ErrWrongPassword, got %v", err)
	}
	if err := v.RemoveRestrictionPassword(restrictPassword); err != nil {
		t.Fatalf("remove: %v", err)
	}
	status, _ := v.RestrictionStatus()
	if status.Configured || status.Open {
		t.Fatalf("status after removal: %+v", status)
	}
}

func TestOpenRestrictedRefusesAWrongPasswordAndABadPeriod(t *testing.T) {
	v, _ := restrictedVault(t)
	if _, err := v.OpenRestricted("nope", 0); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("want ErrWrongPassword, got %v", err)
	}
	if _, err := v.OpenRestricted(restrictPassword, time.Second); err == nil {
		t.Fatal("a one-second period was accepted")
	}
	if _, err := v.OpenRestricted(restrictPassword, 48*time.Hour); err == nil {
		t.Fatal("a two-day period was accepted")
	}
	status, err := v.OpenRestricted(restrictPassword, 5*time.Minute)
	if err != nil || !status.Open || status.IdleSeconds != 300 || status.Until == nil || status.SecondsLeft != 300 {
		t.Fatalf("status %+v, err %v", status, err)
	}
}

// ---------------------------------------------------------------------------
// What a restricted file can and cannot be read through
// ---------------------------------------------------------------------------

func TestARestrictedFileIsListedButNotRead(t *testing.T) {
	v, _ := restrictedVault(t)
	data := bytes.Repeat([]byte("secret "), 500)
	entry := putFile(t, v, "/", "diary.txt", data)
	mark(t, v, "/diary.txt", true)

	listing, err := v.List(MainScope, "/")
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Files) != 1 || listing.Files[0].Name != "diary.txt" ||
		listing.Files[0].Size != int64(len(data)) || !listing.Files[0].Restricted {
		t.Fatalf("listing: %+v", listing.Files)
	}

	_, _, err = v.OpenReadSeeker(t.Context(), entry.ID)
	wantRestricted(t, "OpenReadSeeker", err)
	_, _, err = v.OpenSequential(t.Context(), entry.ID)
	wantRestricted(t, "OpenSequential", err)
	_, _, err = v.Fetch(t.Context(), entry.ID)
	wantRestricted(t, "Fetch", err)
	wantRestricted(t, "CheckReadable", v.CheckReadable(entry.ID))

	openRestricted(t, v, 0)
	if got := readAll(t, v, entry.ID); !bytes.Equal(got, data) {
		t.Fatal("read back different bytes")
	}
	if err := v.CheckReadable(entry.ID); err != nil {
		t.Fatalf("CheckReadable while open: %v", err)
	}
}

func TestTheVaultsOwnReadsAreNotStopped(t *testing.T) {
	v, _ := restrictedVault(t)
	data := []byte("kept for checking")
	entry := putFile(t, v, "/", "a.txt", data)
	mark(t, v, "/a.txt", true)

	body, _, err := v.openSequential(t.Context(), entry.ID, internalRead())
	if err != nil {
		t.Fatalf("internal read: %v", err)
	}
	got, err := io.ReadAll(body)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("internal read: %q, %v", got, err)
	}
	if _, _, err := v.fetch(t.Context(), entry.ID, true); err != nil {
		t.Fatalf("internal fetch: %v", err)
	}
}

func TestClosingStopsAReaderAlreadyOpen(t *testing.T) {
	v, _ := restrictedVault(t)
	entry := putFile(t, v, "/", "film.bin", bytes.Repeat([]byte{7}, 4096))
	mark(t, v, "/film.bin", true)
	openRestricted(t, v, 0)

	reader, err := v.OpenReader(entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 100)
	if _, err := reader.ReadAt(buf, 0); err != nil {
		t.Fatalf("first read: %v", err)
	}
	v.CloseRestricted()
	_, err = reader.ReadAt(buf, 2048)
	wantRestricted(t, "read after close", err)
}

func TestRestrictedFilesCloseWhenUnusedAndWhenTheVaultLocks(t *testing.T) {
	v, clock := restrictedVault(t)
	entry := putFile(t, v, "/", "a.txt", []byte("a"))
	mark(t, v, "/a.txt", true)

	openRestricted(t, v, 10*time.Minute)
	clock.advance(8 * time.Minute)
	if err := v.CheckReadable(entry.ID); err != nil {
		t.Fatalf("8 minutes in: %v", err)
	}
	clock.advance(8 * time.Minute) // 8 since the last use
	if err := v.CheckReadable(entry.ID); err != nil {
		t.Fatalf("a use should have kept it open: %v", err)
	}
	clock.advance(11 * time.Minute)
	wantRestricted(t, "after 11 idle minutes", v.CheckReadable(entry.ID))

	openRestricted(t, v, 0)
	fresh := reopen(t, v)
	fresh.restrict.now = clock.now
	if status, _ := fresh.RestrictionStatus(); status.Open || !status.Configured {
		t.Fatalf("after a lock and unlock: %+v", status)
	}
	wantRestricted(t, "after a relock", fresh.CheckReadable(entry.ID))
}

func TestARestrictedFilesThumbnailIsNeitherListedNorServed(t *testing.T) {
	v, _ := restrictedVault(t)
	shown := putFile(t, v, "/pics", "shown.jpg", []byte("a picture"))
	hidden := putFile(t, v, "/pics", "hidden.jpg", []byte("another picture"))
	for _, e := range []*Entry{shown, hidden} {
		if err := v.SetThumb(t.Context(), e.ID, []byte("tiny jpeg")); err != nil {
			t.Fatalf("SetThumb: %v", err)
		}
	}
	mark(t, v, "/pics/hidden.jpg", true)

	if ids := v.ThumbIDs(MainScope, "/pics"); len(ids) != 1 || ids[0] != shown.ID {
		t.Fatalf("ThumbIDs while closed: %v", ids)
	}
	listing, _ := v.List(MainScope, "/pics")
	if len(listing.Thumbs) != 1 || listing.Thumbs[0] != shown.ID {
		t.Fatalf("listing thumbs while closed: %v", listing.Thumbs)
	}
	_, err := v.Thumb(t.Context(), hidden.ID)
	wantRestricted(t, "Thumb", err)

	openRestricted(t, v, 0)
	if ids := v.ThumbIDs(MainScope, "/pics"); len(ids) != 2 {
		t.Fatalf("ThumbIDs while open: %v", ids)
	}
	if _, err := v.Thumb(t.Context(), hidden.ID); err != nil {
		t.Fatalf("Thumb while open: %v", err)
	}
}

func TestMissingThumbsNeverOffersARestrictedFile(t *testing.T) {
	v, _ := restrictedVault(t)
	putFile(t, v, "/pics", "a.jpg", []byte("a"))
	putFile(t, v, "/pics", "b.jpg", []byte("b"))
	mark(t, v, "/pics/b.jpg", true)
	openRestricted(t, v, 0) // even open: making one means reading it

	gaps, err := v.MissingThumbs(MainScope, "/")
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 1 || len(gaps[0].Files) != 1 || gaps[0].Files[0].Name != "a.jpg" {
		t.Fatalf("gaps: %+v", gaps)
	}
}

// ---------------------------------------------------------------------------
// Folders
// ---------------------------------------------------------------------------

func TestARestrictedFolderRestrictsWhatIsInItAndWhatArrives(t *testing.T) {
	v, _ := restrictedVault(t)
	before := putFile(t, v, "/private/deep", "before.txt", []byte("b"))
	got := mark(t, v, "/private", true)
	if !got.Folder || got.Files != 1 {
		t.Fatalf("mark: %+v", got)
	}
	after := putFile(t, v, "/private", "after.txt", []byte("a"))
	if !after.Restricted {
		t.Fatal("a file uploaded into a restricted folder is not restricted")
	}

	for _, e := range []*Entry{before, after} {
		wantRestricted(t, e.Name, v.CheckReadable(e.ID))
	}
	listing, _ := v.List(MainScope, "/")
	if !listing.RestrictedFolders["/private"] || listing.Restricted != "" {
		t.Fatalf("root listing: %v %q", listing.RestrictedFolders, listing.Restricted)
	}
	inner, _ := v.List(MainScope, "/private/deep")
	if inner.Restricted != "/private" {
		t.Fatalf("inner listing restricted by %q", inner.Restricted)
	}
	err := v.CheckFolderReadable(MainScope, "/private")
	wantRestricted(t, "folder", err)
	if !strings.Contains(err.Error(), "2 restricted files") {
		t.Fatalf("folder refusal does not count: %v", err)
	}
	openRestricted(t, v, 0)
	if err := v.CheckFolderReadable(MainScope, "/private"); err != nil {
		t.Fatalf("folder while open: %v", err)
	}
}

func TestMovesNeverFreeARestrictedFile(t *testing.T) {
	v, _ := restrictedVault(t)
	if err := v.Mkdir(MainScope, "/public"); err != nil {
		t.Fatal(err)
	}
	if err := v.Mkdir(MainScope, "/private"); err != nil {
		t.Fatal(err)
	}
	mark(t, v, "/private", true)

	// Uploaded into the folder, then moved out.
	inside := putFile(t, v, "/private", "in.txt", []byte("i"))
	if _, err := v.Move(t.Context(), inside.ID, "/public", ""); err != nil {
		t.Fatal(err)
	}
	wantRestricted(t, "moved out", v.CheckReadable(inside.ID))

	// Moved in, written, then moved out again.
	outside := putFile(t, v, "/public", "out.txt", []byte("o"))
	if _, err := v.Move(t.Context(), outside.ID, "/private", ""); err != nil {
		t.Fatal(err)
	}
	v.mu.Lock()
	if err := v.persistLocked(); err != nil {
		t.Fatal(err)
	}
	v.mu.Unlock()
	if _, err := v.Move(t.Context(), outside.ID, "/public", ""); err != nil {
		t.Fatal(err)
	}
	wantRestricted(t, "moved in and out", v.CheckReadable(outside.ID))

	// A folder under the restricted one, renamed out of it.
	putFile(t, v, "/private/sub", "s.txt", []byte("s"))
	if err := v.MoveFolder(t.Context(), MainScope, "/private/sub", "/public/sub"); err != nil {
		t.Fatal(err)
	}
	listing, _ := v.List(MainScope, "/public/sub")
	if listing.Restricted != "/public/sub" {
		t.Fatalf("moved folder restricted by %q", listing.Restricted)
	}
}

func TestUnmarkingNeedsRestrictedFilesOpen(t *testing.T) {
	v, _ := restrictedVault(t)
	putFile(t, v, "/", "a.txt", []byte("a"))
	mark(t, v, "/a.txt", true)
	_, err := v.SetRestricted(MainScope, "/a.txt", false)
	wantRestricted(t, "unmark while closed", err)

	openRestricted(t, v, 0)
	if got := mark(t, v, "/a.txt", false); got.Files != 1 || got.Restricted {
		t.Fatalf("unmark: %+v", got)
	}
}

func TestUnmarkingAFolderUnmarksEverythingUnderIt(t *testing.T) {
	v, _ := restrictedVault(t)
	a := putFile(t, v, "/p", "a.txt", []byte("a"))
	b := putFile(t, v, "/p/q", "b.txt", []byte("b"))
	mark(t, v, "/p", true)
	mark(t, v, "/p/q", true)
	openRestricted(t, v, 0)

	if _, err := v.SetRestricted(MainScope, "/p/q", false); !errors.Is(err, ErrRestrictedByFolder) ||
		!strings.Contains(err.Error(), "/p") {
		t.Fatalf("unmarking inside a restricted folder: %v", err)
	}
	if _, err := v.SetRestricted(MainScope, "/p/a.txt", false); !errors.Is(err, ErrRestrictedByFolder) {
		t.Fatalf("unmarking a file inside a restricted folder: %v", err)
	}

	got := mark(t, v, "/p", false)
	if got.Files != 2 {
		t.Fatalf("unmark: %+v", got)
	}
	v.CloseRestricted()
	for _, e := range []*Entry{a, b} {
		if err := v.CheckReadable(e.ID); err != nil {
			t.Fatalf("%s still restricted: %v", e.Name, err)
		}
	}
	listing, _ := v.List(MainScope, "/p")
	if len(listing.RestrictedFolders) != 0 || listing.Restricted != "" {
		t.Fatalf("marks left: %v %q", listing.RestrictedFolders, listing.Restricted)
	}
}

func TestTheTopFolderCannotBeRestricted(t *testing.T) {
	v, _ := restrictedVault(t)
	if _, err := v.SetRestricted(MainScope, "/", true); err == nil {
		t.Fatal("restricted the top folder")
	}
	if _, err := v.SetRestricted(MainScope, "/nowhere", true); err == nil {
		t.Fatal("restricted something that is not there")
	}
}

func TestRestrictionsSurviveAReopen(t *testing.T) {
	v, _ := restrictedVault(t)
	entry := putFile(t, v, "/p", "a.txt", []byte("a"))
	mark(t, v, "/p", true)

	fresh := reopen(t, v)
	wantRestricted(t, "after reopen", fresh.CheckReadable(entry.ID))
	if _, err := fresh.OpenRestricted(restrictPassword, 0); err != nil {
		t.Fatalf("password after reopen: %v", err)
	}
	if err := fresh.CheckReadable(entry.ID); err != nil {
		t.Fatal(err)
	}
}

func TestMergeKeepsRestrictionsFromEitherSide(t *testing.T) {
	local, remote := newManifest(), newManifest()
	local.RestrictedFolders = map[string]bool{"/a": true}
	remote.RestrictedFolders = map[string]bool{"/b": true}
	remote.Restriction = &RestrictionLock{SetAt: time.Unix(5, 0)}
	local.Clock = map[string]uint64{"one": 1}
	remote.Clock = map[string]uint64{"two": 1}

	merged, _ := mergeIndexes(local, remote)
	if !merged.RestrictedFolders["/a"] || !merged.RestrictedFolders["/b"] {
		t.Fatalf("merged marks: %v", merged.RestrictedFolders)
	}
	if merged.Restriction != remote.Restriction {
		t.Fatal("the only password was dropped in the merge")
	}
}

func TestAssigningToASubVaultKeepsRestrictions(t *testing.T) {
	v, _ := restrictedVault(t)
	sub := createSubVault(t, v, "Taxes", subPassword)
	file := putFile(t, v, "/", "loose.txt", []byte("l"))
	inner := putFile(t, v, "/papers/2019", "w2.pdf", []byte("w"))
	mark(t, v, "/loose.txt", true)
	mark(t, v, "/papers", true)

	if _, err := v.Assign(t.Context(), MainScope, "/loose.txt", Scope(sub), false); err != nil {
		t.Fatalf("Assign file: %v", err)
	}
	// Restricted only by the folder above it, which stays behind.
	if _, err := v.Assign(t.Context(), MainScope, "/papers/2019", Scope(sub), false); err != nil {
		t.Fatalf("Assign folder: %v", err)
	}
	for _, e := range []*Entry{file, inner} {
		wantRestricted(t, e.Name, v.CheckReadable(e.ID))
	}
	listing, err := v.List(Scope(sub), "/papers/2019")
	if err != nil {
		t.Fatal(err)
	}
	if listing.Restricted != "/papers/2019" {
		t.Fatalf("assigned folder restricted by %q", listing.Restricted)
	}
}
