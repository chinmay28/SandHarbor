package vault

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/provider"
)

// Several files in hand at once: an import, and the unpacking of an archive.
//
// What these tests watch is the accounts, since that is where "at once" is a
// fact rather than a setting: a paced account takes a moment over every
// write and notes which files had a part in the air together.

// pacedAccounts is three accounts' worth of one in-memory store that is slow
// enough for writes to overlap, and remembers what overlapped.
type pacedAccounts struct {
	delay time.Duration

	mu      sync.Mutex
	objects map[string][]byte
	// flying is the files with a part being written right now, by archive
	// ID, counting the writes each has in the air.
	flying map[string]int
	// most is the most files ever in the air together, and beside is every
	// file that was in the air while another was, by archive ID.
	most   int
	beside map[string]map[string]bool

	// parts counts the parts written, and onPart, when set, is told the
	// count as each lands — a way for a test to act at a known point in a
	// job rather than at a time.
	parts  int
	onPart func(parts int)
}

// archiveOf is the file a part belongs to, from the name the part is stored
// under (see ChunkShardKey), and false for anything that is not a part.
func archiveOf(key string) (string, bool) {
	if key == BackupKey || !strings.HasSuffix(key, ".sand") {
		return "", false
	}
	id, _, ok := strings.Cut(key, "-c")
	return id, ok
}

// put writes one object for one account. stored is the name it is kept under
// here, which has the account in front; key is the name the vault gave it.
func (a *pacedAccounts) put(stored, key string, data []byte) {
	id, part := archiveOf(key)
	if part {
		a.mu.Lock()
		a.flying[id]++
		if len(a.flying) > a.most {
			a.most = len(a.flying)
		}
		for other := range a.flying {
			if other == id {
				continue
			}
			for _, pair := range [][2]string{{id, other}, {other, id}} {
				if a.beside[pair[0]] == nil {
					a.beside[pair[0]] = map[string]bool{}
				}
				a.beside[pair[0]][pair[1]] = true
			}
		}
		a.mu.Unlock()
		time.Sleep(a.delay)
	}

	a.mu.Lock()
	a.objects[stored] = append([]byte(nil), data...)
	var landed func(int)
	count := 0
	if part {
		if a.flying[id]--; a.flying[id] == 0 {
			delete(a.flying, id)
		}
		a.parts++
		landed, count = a.onPart, a.parts
	}
	a.mu.Unlock()
	if landed != nil {
		landed(count)
	}
}

func (a *pacedAccounts) mostAtOnce() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.most
}

func (a *pacedAccounts) wasBeside(id string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.beside[id])
}

// pacedAccount is one account's view of the store: its own keys, kept apart
// from the other accounts' by a prefix.
type pacedAccount struct {
	cfg   provider.Config
	store *pacedAccounts
}

func (p *pacedAccount) key(key string) string { return p.cfg.Options["name"] + "/" + key }

func (p *pacedAccount) Config() provider.Config { return p.cfg }

func (p *pacedAccount) Put(_ context.Context, key string, data []byte) error {
	p.store.put(p.key(key), key, data)
	return nil
}

func (p *pacedAccount) Get(_ context.Context, key string) ([]byte, error) {
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	data, ok := p.store.objects[p.key(key)]
	if !ok {
		return nil, provider.ErrNotFound
	}
	return append([]byte(nil), data...), nil
}

func (p *pacedAccount) Stat(_ context.Context, key string) (provider.ObjectInfo, error) {
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	data, ok := p.store.objects[p.key(key)]
	if !ok {
		return provider.ObjectInfo{}, provider.ErrNotFound
	}
	return provider.ObjectInfo{Key: key, Size: int64(len(data))}, nil
}

func (p *pacedAccount) Delete(_ context.Context, key string) error {
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	delete(p.store.objects, p.key(key))
	return nil
}

func (p *pacedAccount) List(_ context.Context, prefix string) ([]provider.ObjectInfo, error) {
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	var out []provider.ObjectInfo
	mine := p.key(prefix)
	for key, data := range p.store.objects {
		if strings.HasPrefix(key, mine) {
			out = append(out, provider.ObjectInfo{Key: strings.TrimPrefix(key, p.key("")), Size: int64(len(data))})
		}
	}
	return out, nil
}

func (p *pacedAccount) Ping(context.Context) error { return nil }

// pacedVault is an unlocked vault on three paced accounts, set to keep
// `files` files in hand at once, with a machine to import from.
func pacedVault(t *testing.T, files int) (v *Vault, accounts *pacedAccounts, source, root string) {
	t.Helper()

	accounts = &pacedAccounts{
		delay:   3 * time.Millisecond,
		objects: map[string][]byte{},
		flying:  map[string]int{},
		beside:  map[string]map[string]bool{},
	}
	kind := provider.Kind("paced-" + t.Name())
	provider.Register(provider.Spec{
		Kind:        kind,
		Label:       "Paced",
		Description: "An account that takes a moment over every write, for tests.",
		Fields:      []provider.FieldSpec{{Key: "name", Label: "Name"}},
	}, func(cfg provider.Config) (provider.Provider, error) {
		return &pacedAccount{cfg: cfg, store: accounts}, nil
	})

	v, err := Open(filepath.Join(t.TempDir(), "vault.sand"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := v.Init(testPassword, PolicyStrict); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(v.AwaitReadHistory)
	t.Cleanup(v.AwaitBackupSync)
	v.flights.settle = -1

	for _, name := range []string{"a", "b", "c"} {
		if _, err := v.AddProvider(context.Background(), provider.Config{
			Kind: kind, Name: "paced-" + name, Options: map[string]string{"name": name},
		}); err != nil {
			t.Fatalf("AddProvider %s: %v", name, err)
		}
	}

	tune := v.Tuning()
	tune.IngestWindow = files
	v.SetTuning(tune)

	src, root := testSource(t, "desk")
	added, err := v.AddSource(context.Background(), src)
	if err != nil {
		t.Fatalf("AddSource: %v", err)
	}
	return v, accounts, added.ID, root
}

// photos writes n small files under root/dir and returns their names.
func photos(t *testing.T, root, dir string, n int) []string {
	t.Helper()
	var names []string
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("IMG_%04d.jpg", i)
		seed(t, filepath.Join(root, dir, name), fmt.Sprintf("photograph %d %s", i, strings.Repeat("x", 200+i)))
		names = append(names, name)
	}
	return names
}

func storedAt(t *testing.T, v *Vault, full string) *Entry {
	t.Helper()
	e, err := v.EntryByPath(MainScope, full)
	if err != nil {
		t.Fatalf("nothing stored at %s: %v", full, err)
	}
	return e
}

func fetched(t *testing.T, v *Vault, full string) string {
	t.Helper()
	data, _, err := v.Fetch(context.Background(), storedAt(t, v, full).ID)
	if err != nil {
		t.Fatalf("fetching %s: %v", full, err)
	}
	return string(data)
}

// ---------------------------------------------------------------------------
// Import
// ---------------------------------------------------------------------------

func TestImportStoresSeveralFilesAtOnce(t *testing.T) {
	const window, count = 4, 32
	v, accounts, id, root := pacedVault(t, window)
	names := photos(t, root, "trip", count)

	summary, err := v.ImportFromSource(context.Background(), MainScope, id, ImportRequest{
		Paths: []string{"trip"}, Dest: "/",
	})
	if err != nil {
		t.Fatalf("ImportFromSource: %v", err)
	}
	if summary.Imported != count || summary.Failed != 0 || len(summary.Results) != 0 {
		t.Fatalf("summary = %+v, want all %d imported", summary, count)
	}

	if most := accounts.mostAtOnce(); most < 2 {
		t.Errorf("at most %d file was being stored at a time: nothing went abreast", most)
	} else if most > window {
		t.Errorf("%d files were being stored at once, past the %d the machine is set to", most, window)
	}

	// Abreast is not allowed to mean mixed up: every file is its own.
	for i, name := range names {
		want := fmt.Sprintf("photograph %d %s", i, strings.Repeat("x", 200+i))
		if got := fetched(t, v, "/trip/"+name); got != want {
			t.Fatalf("%s reads back as %q", name, got)
		}
	}
}

// One file at once is the import there was before, and is still there for
// the machine or the cloud that wants it.
func TestImportWithOneFileAtOnceStoresOneAtATime(t *testing.T) {
	v, accounts, id, root := pacedVault(t, 1)
	photos(t, root, "trip", 12)

	summary, err := v.ImportFromSource(context.Background(), MainScope, id, ImportRequest{
		Paths: []string{"trip"}, Dest: "/",
	})
	if err != nil || summary.Imported != 12 {
		t.Fatalf("summary = %+v, %v", summary, err)
	}
	if most := accounts.mostAtOnce(); most != 1 {
		t.Fatalf("%d files were being stored at once with the machine set to one", most)
	}
}

// The files in hand may weigh one upload window between them, and a file
// past that is stored the way every file used to be: by itself. That is what
// keeps a folder of films from being as much disk and memory as it is large.
func TestAFilePastTheBudgetIsStoredWithNothingBesideIt(t *testing.T) {
	v, accounts, id, root := pacedVault(t, 4)
	v.chunkSize = 4096
	tune := v.Tuning()
	tune.UploadWindow = 2
	v.SetTuning(tune)
	if _, budget := v.ingestBounds(); budget != 2*4096 {
		t.Fatalf("budget = %d, want two chunks of 4096", budget)
	}

	photos(t, root, "trip", 8)
	seed(t, filepath.Join(root, "trip", "IMG_0003b_film.mkv"), strings.Repeat("a film ", 6000)) // 42,000 bytes
	photos(t, root, "trip/more", 8)

	summary, err := v.ImportFromSource(context.Background(), MainScope, id, ImportRequest{
		Paths: []string{"trip"}, Dest: "/",
	})
	if err != nil || summary.Imported != 17 || summary.Failed != 0 {
		t.Fatalf("summary = %+v, %v; want 17 imported", summary, err)
	}

	film := storedAt(t, v, "/trip/IMG_0003b_film.mkv")
	if n := accounts.wasBeside(film.ArchiveID); n != 0 {
		t.Errorf("the film was being stored beside %d other files", n)
	}
	if accounts.mostAtOnce() < 2 {
		t.Error("the small files around it did not go abreast either")
	}
	if got := fetched(t, v, "/trip/IMG_0003b_film.mkv"); got != strings.Repeat("a film ", 6000) {
		t.Errorf("the film reads back as %d bytes", len(got))
	}
}

// Whoever is watching is shown one file at a time, in the order of the
// selection, each with the tallies of the files before it — which is exactly
// what a one-at-a-time import said, and is what the dialog was built on.
func TestImportAbreastStillReportsEveryFileInOrder(t *testing.T) {
	const count = 40
	v, _, id, root := pacedVault(t, 6)
	photos(t, root, "trip", count)

	var seen []TransferProgress
	summary, err := v.ImportFromSource(context.Background(), MainScope, id, ImportRequest{
		Paths: []string{"trip"}, Dest: "/",
		// Not locked: the import promises never to call this twice at once,
		// and the race detector holds it to that.
		OnProgress: func(at TransferProgress) { seen = append(seen, at) },
	})
	if err != nil || summary.Imported != count {
		t.Fatalf("summary = %+v, %v", summary, err)
	}

	last := 0
	named := map[int]bool{}
	for _, at := range seen {
		if at.Stage == StagePlanning {
			continue
		}
		if at.File < last {
			t.Fatalf("file %d was reported after file %d", at.File, last)
		}
		last = at.File
		named[at.File] = true
		if before := at.Completed + at.Skipped + at.Retimed + at.Failed; before != at.File-1 {
			t.Fatalf("file %d of %d was reported with %d files accounted for before it, want %d",
				at.File, at.Files, before, at.File-1)
		}
		if at.Files != count || at.Name == "" {
			t.Fatalf("report %+v", at)
		}
	}
	for i := 1; i <= count; i++ {
		if !named[i] {
			t.Errorf("file %d was never reported", i)
		}
	}
}

// What failed is listed in the order of the selection, not in the order the
// failures happened to come back.
func TestImportAbreastListsFailuresInSelectionOrder(t *testing.T) {
	const count = 30
	v, _, id, root := pacedVault(t, 6)
	names := photos(t, root, "trip", count)

	// Gone between the walk and the fetch: every third file.
	var gone []string
	removed := false
	summary, err := v.ImportFromSource(context.Background(), MainScope, id, ImportRequest{
		Paths: []string{"trip"}, Dest: "/",
		OnProgress: func(at TransferProgress) {
			if removed || at.Stage == StagePlanning {
				return
			}
			removed = true
			for i := 2; i < count; i += 3 {
				os.Remove(filepath.Join(root, "trip", names[i]))
				gone = append(gone, "trip/"+names[i])
			}
		},
	})
	if err != nil {
		t.Fatalf("ImportFromSource: %v", err)
	}
	if summary.Failed != len(gone) || summary.Imported != count-len(gone) {
		t.Fatalf("summary = %d imported, %d failed; want %d and %d",
			summary.Imported, summary.Failed, count-len(gone), len(gone))
	}

	var listed []string
	for _, r := range summary.Results {
		if r.Error == "" {
			t.Errorf("%s is listed without an error", r.Path)
		}
		listed = append(listed, r.Path)
	}
	if !equal(listed, gone) {
		t.Fatalf("failures listed as\n %v\nwant, in the selection's order,\n %v", listed, gone)
	}
	if !sort.StringsAreSorted(listed) {
		t.Fatalf("the test's own expectation is out of order: %v", listed)
	}
}

// Stopping an import stops it handing out files. What was already stored
// stays, whole, and running it again brings the rest.
func TestCancelledImportAbreastKeepsWhatArrivedAndResumes(t *testing.T) {
	const count = 60
	v, _, id, root := pacedVault(t, 4)
	photos(t, root, "trip", count)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first, err := v.ImportFromSource(ctx, MainScope, id, ImportRequest{
		Paths: []string{"trip"}, Dest: "/",
		OnProgress: func(at TransferProgress) {
			if at.File >= 10 {
				cancel()
			}
		},
	})
	if err != nil {
		t.Fatalf("ImportFromSource: %v", err)
	}
	if first.Imported == 0 || first.Imported >= count {
		t.Fatalf("a cancelled import brought %d of %d files", first.Imported, count)
	}

	listing, err := v.List(MainScope, "/trip")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listing.Files) != first.Imported {
		t.Fatalf("%d files are in the vault and the summary counted %d", len(listing.Files), first.Imported)
	}
	for _, f := range listing.Files {
		if got := fetched(t, v, "/trip/"+f.Name); !strings.HasPrefix(got, "photograph ") {
			t.Fatalf("%s is in the vault and does not read back whole", f.Name)
		}
	}

	second, err := v.ImportFromSource(context.Background(), MainScope, id, ImportRequest{
		Paths: []string{"trip"}, Dest: "/",
	})
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if second.Skipped != first.Imported || second.Imported != count-first.Imported || second.Failed != 0 {
		t.Fatalf("the second run skipped %d and brought %d (failed %d); want %d and %d",
			second.Skipped, second.Imported, second.Failed, first.Imported, count-first.Imported)
	}
}

// ---------------------------------------------------------------------------
// Extract
// ---------------------------------------------------------------------------

func TestExtractStoresSeveralEntriesAtOnce(t *testing.T) {
	const window, count = 4, 30
	v, accounts, _, _ := pacedVault(t, window)

	files := map[string]string{}
	for i := 0; i < count; i++ {
		files[fmt.Sprintf("album/IMG_%04d.jpg", i)] = fmt.Sprintf("photograph %d %s", i, strings.Repeat("y", 100+i))
	}
	blob := zipBytes(t, files)

	report, err := v.Extract(context.Background(), MainScope, "/", "album.zip",
		bytes.NewReader([]byte(blob)), int64(len(blob)), ExtractOptions{})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if report.Extracted != count || report.Failed != 0 {
		t.Fatalf("report = %+v, want %d extracted", report, count)
	}
	if most := accounts.mostAtOnce(); most < 2 {
		t.Errorf("at most %d entry was being stored at a time: nothing went abreast", most)
	} else if most > window {
		t.Errorf("%d entries were being stored at once, past the %d the machine is set to", most, window)
	}
	for name, want := range files {
		if got := fetched(t, v, "/"+name); got != want {
			t.Fatalf("%s reads back as %q", name, got)
		}
	}

	// Nothing is left on this machine's disk from having read them here
	// first.
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(v.Path()), ".sand-upload-*")); len(left) != 0 {
		t.Errorf("%d spools were left behind", len(left))
	}
}

// What an archive's entries came to is reported in the archive's order even
// though they were stored in whatever order the accounts answered.
func TestExtractAbreastReportsInArchiveOrder(t *testing.T) {
	v, _, _, _ := pacedVault(t, 6)

	files := map[string]string{}
	for i := 0; i < 24; i++ {
		files[fmt.Sprintf("album/%02d.txt", i)] = fmt.Sprintf("entry %d", i)
	}
	// Refused where they are met: a path that climbs out of its folder.
	files["album/05/../../../escape-a.txt"] = "x"
	files["album/15/../../../escape-b.txt"] = "x"
	blob := zipBytes(t, files)

	report, err := v.Extract(context.Background(), MainScope, "/", "album.zip",
		bytes.NewReader([]byte(blob)), int64(len(blob)), ExtractOptions{})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if report.Extracted != 24 || report.Failed != 2 {
		t.Fatalf("report = %+v, want 24 extracted and 2 refused", report)
	}
	if len(report.Failures) != 2 ||
		!strings.Contains(report.Failures[0], "escape-a.txt") || !strings.Contains(report.Failures[1], "escape-b.txt") {
		t.Fatalf("failures = %v, want the two refused entries in the archive's order", report.Failures)
	}

	// Run again, everything is already there: nothing is stored twice.
	again, err := v.Extract(context.Background(), MainScope, "/", "album.zip",
		bytes.NewReader([]byte(blob)), int64(len(blob)), ExtractOptions{})
	if err != nil || again.Present != 24 || again.Extracted != 0 {
		t.Fatalf("second run = %+v, %v; want all 24 already present", again, err)
	}
}

func TestCancelledExtractAbreastStopsAndLeavesNoSpools(t *testing.T) {
	v, accounts, _, _ := pacedVault(t, 4)
	accounts.delay = 10 * time.Millisecond

	files := map[string]string{}
	for i := 0; i < 80; i++ {
		files[fmt.Sprintf("album/%03d.txt", i)] = fmt.Sprintf("entry %d", i)
	}
	blob := zipBytes(t, files)

	// Stopped at a point in the work, not at a time: progress is said on a
	// clock, and eighty small entries can be done before it first ticks.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const stopAfterParts = 24 // eight files' worth, at three parts each
	accounts.onPart = func(parts int) {
		if parts >= stopAfterParts {
			cancel()
		}
	}
	report, err := v.Extract(ctx, MainScope, "/", "album.zip",
		bytes.NewReader([]byte(blob)), int64(len(blob)), ExtractOptions{})
	if err == nil {
		t.Fatalf("a cancelled extraction reported no error: %+v", report)
	}
	// Four files were in hand when it stopped, so at least four of the
	// eight files' worth of parts belonged to files that finished, and at
	// most the four in hand were stored after it.
	if report.Extracted < 4 || report.Extracted > 16 {
		t.Fatalf("a cancelled extraction stored %d of 80", report.Extracted)
	}
	// Stopped, not failed: the entries in hand when it stopped are not
	// casualties to list.
	if report.Failed != 0 {
		t.Errorf("a cancelled extraction listed %d failures: %v", report.Failed, report.Failures)
	}

	listing, lerr := v.List(MainScope, "/album")
	if lerr != nil {
		t.Fatalf("List: %v", lerr)
	}
	if len(listing.Files) != report.Extracted {
		t.Errorf("%d files are in the vault and the report counted %d", len(listing.Files), report.Extracted)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(v.Path()), ".sand-upload-*")); len(left) != 0 {
		t.Errorf("%d spools were left behind", len(left))
	}
}
