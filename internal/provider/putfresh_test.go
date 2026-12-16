package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A part of a file being uploaded is stored under a name minted a moment
// ago, so finding out whether the name is taken — which for several services
// is a listing of everything the account holds — is a question with a known
// answer. These tests are about that question not being asked: each one
// counts the asking on the service's stand-in.

// plainStore is a backend that only knows Put, for the helper's fallback.
type plainStore struct {
	Provider
	puts map[string][]byte
}

func (p *plainStore) Put(_ context.Context, key string, data []byte) error {
	p.puts[key] = data
	return nil
}

// freshStore is one that says it can skip the look.
type freshStore struct {
	plainStore
	fresh map[string][]byte
}

func (p *freshStore) PutFresh(_ context.Context, key string, data []byte) error {
	p.fresh[key] = data
	return nil
}

func TestPutFreshUsesTheShortWayOnlyWhereThereIsOne(t *testing.T) {
	ctx := context.Background()

	plain := &plainStore{puts: map[string][]byte{}}
	if err := PutFresh(ctx, plain, "a.sand", []byte("one")); err != nil {
		t.Fatal(err)
	}
	if string(plain.puts["a.sand"]) != "one" {
		t.Errorf("a backend with no short way did not get an ordinary Put: %v", plain.puts)
	}

	fresh := &freshStore{plainStore: plainStore{puts: map[string][]byte{}}, fresh: map[string][]byte{}}
	if err := PutFresh(ctx, fresh, "a.sand", []byte("one")); err != nil {
		t.Fatal(err)
	}
	if string(fresh.fresh["a.sand"]) != "one" || len(fresh.puts) != 0 {
		t.Errorf("fresh = %v, puts = %v; want the part through PutFresh alone", fresh.fresh, fresh.puts)
	}
}

// Every backend that has a look to skip says so through the one interface.
func TestTheBackendsWithALookToSkipAreFreshPutters(t *testing.T) {
	for name, p := range map[string]any{
		"box":      &boxProvider{},
		"drime":    &drimeProvider{},
		"filen":    &filenProvider{},
		"internxt": &internxtProvider{},
		"gdrive":   &gdriveProvider{},
	} {
		if _, ok := p.(FreshPutter); !ok {
			t.Errorf("%s does not implement FreshPutter", name)
		}
	}
}

func boxOnStub(t *testing.T) (*boxProvider, *boxStub) {
	t.Helper()
	stub := newBoxStub(t)
	server := httptest.NewServer(stub)
	restoreAPI, restoreUpload := boxAPI, boxUpload
	boxAPI, boxUpload = server.URL+"/2.0", server.URL+"/api/2.0"
	t.Cleanup(func() {
		boxAPI, boxUpload = restoreAPI, restoreUpload
		server.Close()
	})
	return newTestBox(), stub
}

func TestBoxPutFreshDoesNotListTheFolder(t *testing.T) {
	p, stub := boxOnStub(t)
	ctx := context.Background()

	// What an ordinary Put of a new name costs, for the comparison.
	if err := p.Put(ctx, "old-c000000.1.sand", []byte("old")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if stub.listings == 0 {
		t.Fatal("an ordinary Put of a new name did not list the folder; this test is not measuring anything")
	}

	stub.listings = 0
	for _, key := range []string{"new-c000000.1.sand", "new-c000001.1.sand", "new-c000002.1.sand"} {
		if err := p.PutFresh(ctx, key, []byte(key)); err != nil {
			t.Fatalf("PutFresh %s: %v", key, err)
		}
	}
	if stub.listings != 0 {
		t.Errorf("three fresh parts listed the folder %d times, want none", stub.listings)
	}
	// Stored, and remembered: reading one back needs no listing either.
	got, err := p.Get(ctx, "new-c000001.1.sand")
	if err != nil || string(got) != "new-c000001.1.sand" {
		t.Errorf("Get = %q, %v", got, err)
	}
	if stub.listings != 0 {
		t.Errorf("reading a part just stored listed the folder %d times", stub.listings)
	}
}

// The promise broken: the name was taken after all. Box says so, and the
// part goes in as an ordinary Put would have put it — one file, new bytes.
func TestBoxPutFreshOfATakenNameStillReplacesIt(t *testing.T) {
	first, stub := boxOnStub(t)
	ctx := context.Background()
	if err := first.Put(ctx, "k.sand", []byte("before")); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// Another process, which has never heard of the file.
	second := newTestBox()
	if err := second.PutFresh(ctx, "k.sand", []byte("after")); err != nil {
		t.Fatalf("PutFresh over a taken name: %v", err)
	}
	if len(stub.names) != 1 {
		t.Errorf("files in the folder = %v, want the one", stub.names)
	}
	got, err := second.Get(ctx, "k.sand")
	if err != nil || string(got) != "after" {
		t.Errorf("Get = %q, %v; want the bytes PutFresh wrote", got, err)
	}
}

const drimeListing = "/api/v1/drive/file-entries"

func TestDrimePutFreshDoesNotListTheFolder(t *testing.T) {
	p, stub := newTestDrime(t)
	ctx := context.Background()

	if err := p.Put(ctx, "old-c000000.1.sand", []byte("old")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if stub.requests[drimeListing] == 0 {
		t.Fatal("an ordinary Put of a new name did not list the folder; this test is not measuring anything")
	}

	stub.requests[drimeListing] = 0
	for _, key := range []string{"new-c000000.1.sand", "new-c000001.1.sand", "new-c000002.1.sand"} {
		if err := p.PutFresh(ctx, key, []byte(key)); err != nil {
			t.Fatalf("PutFresh %s: %v", key, err)
		}
	}
	if n := stub.requests[drimeListing]; n != 0 {
		t.Errorf("three fresh parts listed the folder %d times, want none", n)
	}
	got, err := p.Get(ctx, "new-c000002.1.sand")
	if err != nil || string(got) != "new-c000002.1.sand" {
		t.Errorf("Get = %q, %v", got, err)
	}
}

// A fresh part whose upload had to be tried twice may have been stored
// twice, and Drime keeps both. That look is not skipped.
func TestDrimePutFreshStillClearsWhatARetryLeft(t *testing.T) {
	p, stub := newTestDrime(t)
	ctx := context.Background()
	stub.ghost = true

	if err := p.PutFresh(ctx, "g-c000000.1.sand", []byte("ghost")); err != nil {
		t.Fatalf("PutFresh: %v", err)
	}
	named := 0
	for _, f := range stub.files {
		if f.name == "g-c000000.1.sand" {
			named++
		}
	}
	if named != 1 {
		t.Errorf("%d files under the key after a retried upload, want 1", named)
	}
}

func TestFilenPutFreshDoesNotListTheFolder(t *testing.T) {
	p, stub, _ := newTestFilen(t, 3, nil)
	ctx := context.Background()

	if err := p.Put(ctx, "old-c000000.1.sand", []byte("old")); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// The listings an ordinary Put of a new name asks for, to compare with.
	stub.listings = 0
	if err := p.Put(ctx, "old-c000001.1.sand", []byte("old")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if stub.listings == 0 {
		t.Fatal("an ordinary Put of a new name did not list the folder; this test is not measuring anything")
	}

	stub.listings = 0
	for _, key := range []string{"new-c000000.1.sand", "new-c000001.1.sand", "new-c000002.1.sand"} {
		if err := p.PutFresh(ctx, key, []byte(key)); err != nil {
			t.Fatalf("PutFresh %s: %v", key, err)
		}
	}
	if stub.listings != 0 {
		t.Errorf("three fresh parts listed the folder %d times, want none", stub.listings)
	}
	got, err := p.Get(ctx, "new-c000000.1.sand")
	if err != nil || string(got) != "new-c000000.1.sand" {
		t.Errorf("Get = %q, %v", got, err)
	}
}

func TestInternxtPutFreshDoesNotListTheFolder(t *testing.T) {
	p, stub, _ := newTestInternxt(t, nil)
	ctx := context.Background()

	if err := p.Put(ctx, "old-c000000.1.sand", []byte("old")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if stub.fileListings == 0 {
		t.Fatal("an ordinary Put of a new name did not list the folder; this test is not measuring anything")
	}

	stub.fileListings = 0
	for _, key := range []string{"new-c000000.1.sand", "new-c000001.1.sand", "new-c000002.1.sand"} {
		if err := p.PutFresh(ctx, key, []byte(key)); err != nil {
			t.Fatalf("PutFresh %s: %v", key, err)
		}
	}
	if stub.fileListings != 0 {
		t.Errorf("three fresh parts listed the folder %d times, want none", stub.fileListings)
	}
	got, err := p.Get(ctx, "new-c000001.1.sand")
	if err != nil || string(got) != "new-c000001.1.sand" {
		t.Errorf("Get = %q, %v", got, err)
	}
}

// The promise broken: Internxt refuses the second record of a name, and the
// part goes round again the ordinary way — old copy aside, new one in.
func TestInternxtPutFreshOfATakenNameStillReplacesIt(t *testing.T) {
	p, stub, _ := newTestInternxt(t, nil)
	ctx := context.Background()
	if err := p.Put(ctx, "k.sand", []byte("before")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	// As a process that has never heard of the file would be.
	p.forget("k.sand")

	if err := p.PutFresh(ctx, "k.sand", []byte("after")); err != nil {
		t.Fatalf("PutFresh over a taken name: %v", err)
	}
	stub.mu.Lock()
	records := len(stub.files)
	stub.mu.Unlock()
	if records != 1 {
		t.Errorf("%d records in the folder, want the one", records)
	}
	got, err := p.Get(ctx, "k.sand")
	if err != nil || string(got) != "after" {
		t.Errorf("Get = %q, %v; want the bytes PutFresh wrote", got, err)
	}
}

func TestGDrivePutFreshDoesNotSearchForOtherCopies(t *testing.T) {
	stub := newDriveStub(t)
	stub.install(t)
	ctx := context.Background()
	p := driveProvider(t, map[string]string{"folder": "SAND"})

	// The first write finds or makes the folder; after it, a Put's only
	// search is the one for other copies of the key.
	if err := p.Put(ctx, "old-c000000.1.sand", []byte("old")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	before := len(stub.queries)
	if err := p.Put(ctx, "old-c000001.1.sand", []byte("old")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if len(stub.queries) == before {
		t.Fatal("an ordinary Put made no search; this test is not measuring anything")
	}

	before = len(stub.queries)
	fresh := p.(FreshPutter)
	for _, key := range []string{"new-c000000.1.sand", "new-c000001.1.sand", "new-c000002.1.sand"} {
		if err := fresh.PutFresh(ctx, key, []byte(key)); err != nil {
			t.Fatalf("PutFresh %s: %v", key, err)
		}
	}
	if asked := stub.queries[before:]; len(asked) != 0 {
		t.Errorf("three fresh parts made %d searches, want none: %q", len(asked), asked)
	}
	if stored := stub.byKey("new-c000001.1.sand"); len(stored) != 1 || string(stored[0].Data) != "new-c000001.1.sand" {
		t.Errorf("stored under the key = %+v, want the one part", stored)
	}
	got, err := p.Get(ctx, "new-c000002.1.sand")
	if err != nil || string(got) != "new-c000002.1.sand" {
		t.Errorf("Get = %q, %v", got, err)
	}
}

// webdavStore is a WebDAV server small enough to read: collections that have
// to be made before anything goes in them, and a record of what was asked.
type webdavStore struct {
	mu          sync.Mutex
	collections map[string]bool
	objects     map[string][]byte
	asked       []string
	// missing is what a PUT into a collection that is not there answers.
	missing int
}

func (s *webdavStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := strings.TrimSuffix(r.URL.Path, "/")
	s.asked = append(s.asked, r.Method+" "+path)

	switch r.Method {
	case "MKCOL":
		if s.collections[path] {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s.collections[path] = true
		w.WriteHeader(http.StatusCreated)
	case http.MethodPut:
		parent := path[:strings.LastIndex(path, "/")]
		if !s.collections[parent] {
			w.WriteHeader(s.missing)
			return
		}
		body, _ := io.ReadAll(r.Body)
		s.objects[path] = body
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *webdavStore) count(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, asked := range s.asked {
		if strings.HasPrefix(asked, method+" ") {
			n++
		}
	}
	return n
}

func webdavOnStore(t *testing.T, missing int) (Provider, *webdavStore) {
	t.Helper()
	store := &webdavStore{
		collections: map[string]bool{"/dav": true},
		objects:     map[string][]byte{},
		missing:     missing,
	}
	server := httptest.NewServer(store)
	t.Cleanup(server.Close)
	p, err := New(Config{Kind: KindWebDAV, Options: map[string]string{
		"url": server.URL + "/dav", "username": "alice", "password": "app-password", "prefix": "sand/parts",
	}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return p, store
}

func TestWebDAVMakesAFolderOnceNotBeforeEveryPart(t *testing.T) {
	p, store := webdavOnStore(t, http.StatusConflict)
	ctx := context.Background()

	if err := p.Put(ctx, "a-c000000.1.sand", []byte("one")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	first := store.count("MKCOL")
	if first == 0 {
		t.Fatal("the first Put made no collection; this test is not measuring anything")
	}
	for _, key := range []string{"a-c000001.1.sand", "a-c000002.1.sand", "b-c000000.1.sand"} {
		if err := p.Put(ctx, key, []byte(key)); err != nil {
			t.Fatalf("Put %s: %v", key, err)
		}
	}
	if again := store.count("MKCOL") - first; again != 0 {
		t.Errorf("three more parts into the same folder sent %d more MKCOLs, want none: %v", again, store.asked)
	}
	if got := store.count(http.MethodPut); got != 4 {
		t.Errorf("PUTs = %d, want one for each of the 4 parts", got)
	}
	if string(store.objects["/dav/sand/parts/b-c000000.1.sand"]) != "b-c000000.1.sand" {
		t.Errorf("stored = %v", store.objects)
	}
}

// Somebody removes the folder while SAND is running. What is remembered is
// then wrong, the server says so, and the part is stored all the same.
func TestWebDAVMakesTheFolderAgainWhenItHasGone(t *testing.T) {
	for name, missing := range map[string]int{"409": http.StatusConflict, "404": http.StatusNotFound} {
		t.Run(name, func(t *testing.T) {
			p, store := webdavOnStore(t, missing)
			ctx := context.Background()
			if err := p.Put(ctx, "a-c000000.1.sand", []byte("one")); err != nil {
				t.Fatalf("Put: %v", err)
			}

			store.mu.Lock()
			store.collections = map[string]bool{"/dav": true}
			store.objects = map[string][]byte{}
			store.mu.Unlock()

			if err := p.Put(ctx, "a-c000001.1.sand", []byte("two")); err != nil {
				t.Fatalf("Put after the folder was removed: %v", err)
			}
			if string(store.objects["/dav/sand/parts/a-c000001.1.sand"]) != "two" {
				t.Errorf("stored = %v, want the part in the folder made again", store.objects)
			}

			// And it is remembered again, not asked after from then on.
			before := store.count("MKCOL")
			if err := p.Put(ctx, "a-c000002.1.sand", []byte("three")); err != nil {
				t.Fatalf("Put: %v", err)
			}
			if again := store.count("MKCOL") - before; again != 0 {
				t.Errorf("the next part sent %d MKCOLs, want none", again)
			}
		})
	}
}

// A refusal that is not about the folder is reported as it came, once: a
// full account is not a reason to make collections and try again.
func TestWebDAVDoesNotRetryARefusalThatIsNotAboutTheFolder(t *testing.T) {
	var puts int
	full := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "MKCOL":
			w.WriteHeader(http.StatusCreated)
		case http.MethodPut:
			puts++
			if full {
				w.WriteHeader(http.StatusInsufficientStorage)
				return
			}
			w.WriteHeader(http.StatusCreated)
		}
	}))
	defer server.Close()
	p, err := New(Config{Kind: KindWebDAV, Options: map[string]string{
		"url": server.URL + "/dav", "username": "alice", "password": "app-password", "prefix": "sand",
	}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	if err := p.Put(ctx, "a.sand", []byte("one")); err != nil {
		t.Fatalf("Put: %v", err)
	}

	full, puts = true, 0
	if err := p.Put(ctx, "b.sand", []byte("two")); err == nil {
		t.Fatal("a Put the server refused was reported as stored")
	}
	if puts != 1 {
		t.Errorf("the refused part was sent %d times, want once", puts)
	}
}

func TestProtonCLIAsksAfterTheFolderOnceNotBeforeEveryPart(t *testing.T) {
	p, remote := protonCLITestProvider(t, nil)
	ctx := context.Background()

	for _, key := range []string{"one.sand", "two.sand", "three.sand", "four.sand"} {
		if err := p.Put(ctx, key, []byte(key)); err != nil {
			t.Fatalf("Put %s: %v", key, err)
		}
	}
	calls := protonCLICalls(t, remote)
	// The first part finds the folder missing and makes it, a level at a
	// time; the three after it take it to be there.
	asked := protonCLICountCalls(calls, "info /my-files/sand")
	if asked == 0 {
		t.Fatalf("the folder was never asked after: %v", calls)
	}

	if err := os.Remove(filepath.Join(remote, ".calls")); err != nil {
		t.Fatalf("clearing the call log: %v", err)
	}
	for _, key := range []string{"five.sand", "six.sand"} {
		if err := p.Put(ctx, key, []byte(key)); err != nil {
			t.Fatalf("Put %s: %v", key, err)
		}
	}
	if again := protonCLICountCalls(protonCLICalls(t, remote), "info "); again != 0 {
		t.Errorf("two more parts asked after the folder %d times, want none: %v", again, protonCLICalls(t, remote))
	}
	for _, key := range []string{"one.sand", "six.sand"} {
		if _, err := os.Stat(filepath.Join(remote, "my-files", "sand", key)); err != nil {
			t.Errorf("%s is not in the folder: %v", key, err)
		}
	}
}

// The folder removed while SAND is running: the upload fails, the folder is
// looked for, found gone, made, and the part sent again.
func TestProtonCLIMakesTheFolderAgainWhenItHasGone(t *testing.T) {
	p, remote := protonCLITestProvider(t, nil)
	ctx := context.Background()
	if err := p.Put(ctx, "one.sand", []byte("one")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(remote, "my-files", "sand")); err != nil {
		t.Fatal(err)
	}

	if err := p.Put(ctx, "two.sand", []byte("two")); err != nil {
		t.Fatalf("Put after the folder was removed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(remote, "my-files", "sand", "two.sand"))
	if err != nil || string(got) != "two" {
		t.Errorf("two.sand = %q, %v; want the part in the folder made again", got, err)
	}
}

// An upload that fails with the folder where it always was is the upload's
// own failure, reported as it came and not tried a second time.
func TestProtonCLIDoesNotRetryAnUploadThatFailedForAnotherReason(t *testing.T) {
	p, remote := protonCLITestProvider(t, nil)
	ctx := context.Background()
	if err := p.Put(ctx, "one.sand", []byte("one")); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// The stand-in copies the part into the folder. With a directory of the
	// part's name already there, holding another of the same name, the copy
	// has nowhere to land — and the folder has not moved.
	if err := os.MkdirAll(filepath.Join(remote, "my-files", "sand", "two.sand", "two.sand"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(remote, ".calls")); err != nil {
		t.Fatalf("clearing the call log: %v", err)
	}
	if err := p.Put(ctx, "two.sand", []byte("two")); err == nil {
		t.Fatal("an upload the client failed was reported as stored")
	}
	// It looked once, found the folder there, and left it at that.
	calls := protonCLICalls(t, remote)
	if asked := protonCLICountCalls(calls, "info /my-files/sand"); asked != 1 {
		t.Errorf("the folder was asked after %d times, want once: %v", asked, calls)
	}
	if !p.folderSeen {
		t.Error("the folder is there and was looked at, but is no longer taken to be")
	}
}
