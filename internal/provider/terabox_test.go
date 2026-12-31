package provider

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// teraboxStub is enough of TeraBox's web API to drive the backend: a tree of
// paths, the page token dance, uploads in pieces, a file manager that deletes
// and renames, and both ways to a download. It behaves the way the service is
// understood to — most of all, it does not overwrite: a second file under a
// name is filed as "name(1)".
type teraboxStub struct {
	t   *testing.T
	url string
	mu  sync.Mutex

	nextID  int64
	entries map[string]*teraboxStubEntry // absolute path -> entry
	uploads map[string]map[int][]byte    // upload id -> pieces

	token      string // the page token the API insists on
	tokenPages int    // how many times the home page was fetched
	requests   map[string]int

	// Faults.
	badCookie      bool              // every API call answers errno -6
	metaBroken     bool              // the lookup by path answers an errno
	listErrno      int               // the listing answers this errno
	repeatPages    bool              // the listing ignores the page number
	signedBroken   bool              // the signed download answers an errno
	dlinkBroken    bool              // lookups carry an address that 404s
	corruptPiece   bool              // a piece is acknowledged with the wrong MD5
	silentCreate   bool              // a created file's answer leaves the path out
	refuseDelete   bool              // the file manager refuses every delete
	refuseRename   bool              // the file manager refuses every rename
	truncate       bool              // downloads answer a 200 with a short body
	failures       map[string]int    // path -> 500s left to answer
	removed        []string          // paths the file manager deleted
	downloadedFrom map[string]int    // "signed" / "dlink" -> count
	cookiesSeen    map[string]string // route -> Cookie header last sent
}

type teraboxStubEntry struct {
	id    int64
	dir   bool
	body  []byte
	mtime int64
}

const teraboxTestCookie = "ndus=Yabc123; lang=en"

func newTeraboxStub(t *testing.T) *teraboxStub {
	return &teraboxStub{
		t:              t,
		nextID:         1000,
		entries:        map[string]*teraboxStubEntry{},
		uploads:        map[string]map[int][]byte{},
		token:          "TOKEN0",
		requests:       map[string]int{},
		failures:       map[string]int{},
		downloadedFrom: map[string]int{},
		cookiesSeen:    map[string]string{},
	}
}

func (s *teraboxStub) mint() int64 {
	s.nextID++
	return s.nextID
}

// place files an entry at p, or at the first free "p(n)" when p is taken,
// and answers where it went.
func (s *teraboxStub) place(p string, entry *teraboxStubEntry) string {
	at := p
	for n := 1; s.entries[at] != nil; n++ {
		at = fmt.Sprintf("%s(%d)", p, n)
	}
	entry.id = s.mint()
	entry.mtime = time.Now().Unix()
	s.entries[at] = entry
	return at
}

func (s *teraboxStub) item(p string) map[string]any {
	e := s.entries[p]
	isdir := 0
	if e.dir {
		isdir = 1
	}
	return map[string]any{
		"fs_id":           e.id,
		"path":            p,
		"server_filename": path.Base(p),
		"size":            len(e.body),
		"isdir":           isdir,
	}
}

func (s *teraboxStub) json(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		s.t.Errorf("stub: encoding answer: %v", err)
	}
}

func (s *teraboxStub) errno(w http.ResponseWriter, n int) {
	s.json(w, map[string]any{"errno": n})
}

func (s *teraboxStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	route := r.URL.Path
	s.requests[route]++
	s.cookiesSeen[route] = r.Header.Get("Cookie")
	if s.failures[route] > 0 {
		s.failures[route]--
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(nginx500))
		return
	}

	switch {
	case route == "/":
		s.tokenPages++
		fmt.Fprintf(w, "<html><script>var templateData = `function%%20fn%%28a%%29%%7Bwindow.jsToken%%20%%3D%%20a%%7D%%3Bfn%%28%%22%s%%22%%29`</script></html>", s.token)
		return
	case route == "/rest/2.0/pcs/file":
		s.json(w, map[string]any{"host": s.url})
		return
	case strings.HasPrefix(route, "/data/"):
		s.serveData(w, r)
		return
	}

	// Everything else is the API proper: signed in, and carrying the token.
	if s.badCookie || r.Header.Get("Cookie") != teraboxTestCookie {
		s.errno(w, -6)
		return
	}
	q := r.URL.Query()
	if q.Get("app_id") != "250528" || q.Get("channel") != "dubox" || q.Get("web") != "1" {
		s.t.Errorf("stub: %s arrived without the fixed parameters: %s", route, r.URL.RawQuery)
	}
	if route != "/api/check/login" && q.Get("jsToken") != s.token {
		s.errno(w, 4000023)
		return
	}
	if err := r.ParseForm(); err != nil && r.Method == http.MethodPost && route != "/rest/2.0/pcs/superfile2" {
		s.t.Errorf("stub: %s: %v", route, err)
	}

	switch route {
	case "/api/check/login":
		s.errno(w, 0)
	case "/api/quota":
		var used int
		for _, e := range s.entries {
			used += len(e.body)
		}
		s.json(w, map[string]any{"errno": 0, "used": used, "total": 1 << 40})
	case "/api/list":
		s.serveList(w, q.Get("dir"), q.Get("page"), q.Get("num"))
	case "/api/filemetas":
		s.serveMeta(w, q.Get("target"))
	case "/api/precreate":
		id := "upload-" + strconv.FormatInt(s.mint(), 10)
		s.uploads[id] = map[int][]byte{}
		s.json(w, map[string]any{"errno": 0, "uploadid": id, "return_type": 1})
	case "/rest/2.0/pcs/superfile2":
		s.servePiece(w, r)
	case "/api/create":
		s.serveCreate(w, r)
	case "/api/filemanager":
		s.serveManage(w, r)
	case "/api/home/info":
		s.json(w, map[string]any{"errno": 0, "data": map[string]any{"sign1": "sign-one", "sign3": "sign-three", "timestamp": 1700000000}})
	case "/api/download":
		s.serveDownload(w, q)
	default:
		s.t.Errorf("stub: unexpected request %s %s", r.Method, route)
		http.NotFound(w, r)
	}
}

func (s *teraboxStub) serveList(w http.ResponseWriter, dir, page, num string) {
	if s.listErrno != 0 {
		s.errno(w, s.listErrno)
		return
	}
	if e := s.entries[dir]; dir != "/" && (e == nil || !e.dir) {
		s.errno(w, -9)
		return
	}
	var children []string
	for p := range s.entries {
		if path.Dir(p) == dir {
			children = append(children, p)
		}
	}
	sort.Strings(children)

	pageNo, _ := strconv.Atoi(page)
	size, _ := strconv.Atoi(num)
	if pageNo < 1 || size < 1 {
		s.t.Errorf("stub: listing asked for page %q of %q", page, num)
	}
	if s.repeatPages {
		pageNo = 1
	}
	start := min((pageNo-1)*size, len(children))
	end := min(start+size, len(children))
	list := []map[string]any{}
	for _, p := range children[start:end] {
		list = append(list, s.item(p))
	}
	s.json(w, map[string]any{"errno": 0, "list": list})
}

func (s *teraboxStub) serveMeta(w http.ResponseWriter, target string) {
	var targets []string
	if err := json.Unmarshal([]byte(target), &targets); err != nil || len(targets) != 1 {
		s.t.Errorf("stub: lookup target %q", target)
	}
	if s.metaBroken {
		s.errno(w, 2)
		return
	}
	if s.entries[targets[0]] == nil {
		// Not a clean "absent": an errno shared with other failures, which is
		// why the backend never reads this answer as not-found.
		s.json(w, map[string]any{"errno": 12, "info": []map[string]any{{"errno": -9}}})
		return
	}
	item := s.item(targets[0])
	item["dlink"] = s.url + "/data/dlink/" + strconv.FormatInt(s.entries[targets[0]].id, 10)
	if s.dlinkBroken {
		item["dlink"] = s.url + "/data/nowhere/0"
	}
	s.json(w, map[string]any{"errno": 0, "info": []map[string]any{item}})
}

func (s *teraboxStub) servePiece(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	pieces, ok := s.uploads[q.Get("uploadid")]
	if !ok || q.Get("method") != "upload" {
		s.json(w, map[string]any{"error_code": 31299, "error_msg": "no such upload"})
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		s.t.Errorf("stub: piece without a file field: %v", err)
		return
	}
	body, _ := io.ReadAll(file)
	seq, _ := strconv.Atoi(q.Get("partseq"))
	pieces[seq] = body
	sum := md5.Sum(body)
	digest := hex.EncodeToString(sum[:])
	if s.corruptPiece {
		digest = strings.Repeat("0", 32)
	}
	s.json(w, map[string]any{"md5": digest, "partseq": q.Get("partseq"), "uploadid": q.Get("uploadid")})
}

func (s *teraboxStub) serveCreate(w http.ResponseWriter, r *http.Request) {
	target := r.PostForm.Get("path")
	if r.PostForm.Get("isdir") == "1" {
		at := s.place(target, &teraboxStubEntry{dir: true})
		s.json(w, map[string]any{"errno": 0, "path": at, "isdir": 1})
		return
	}

	id := r.PostForm.Get("uploadid")
	pieces, ok := s.uploads[id]
	if !ok {
		s.errno(w, 2)
		return
	}
	var blocks []string
	if err := json.Unmarshal([]byte(r.PostForm.Get("block_list")), &blocks); err != nil {
		s.t.Errorf("stub: block list %q", r.PostForm.Get("block_list"))
	}
	var body []byte
	for seq, want := range blocks {
		piece, ok := pieces[seq]
		sum := md5.Sum(piece)
		if !ok || hex.EncodeToString(sum[:]) != want {
			s.errno(w, 2)
			return
		}
		body = append(body, piece...)
	}
	if size, _ := strconv.Atoi(r.PostForm.Get("size")); size != len(body) || len(blocks) != len(pieces) {
		s.errno(w, 2)
		return
	}
	delete(s.uploads, id)
	if r.URL.Query().Get("rtype") != "1" {
		s.t.Errorf("stub: file created with rtype %q", r.URL.Query().Get("rtype"))
	}

	at := s.place(target, &teraboxStubEntry{body: body})
	answer := map[string]any{"errno": 0, "fs_id": s.entries[at].id, "path": at, "size": len(body)}
	if s.silentCreate {
		delete(answer, "path")
	}
	s.json(w, answer)
}

func (s *teraboxStub) serveManage(w http.ResponseWriter, r *http.Request) {
	list := r.PostForm.Get("filelist")
	switch opera := r.URL.Query().Get("opera"); opera {
	case "delete":
		var targets []string
		if err := json.Unmarshal([]byte(list), &targets); err != nil {
			s.t.Errorf("stub: delete list %q", list)
		}
		info := []map[string]any{}
		failed := 0
		for _, target := range targets {
			if s.refuseDelete || s.entries[target] == nil {
				info = append(info, map[string]any{"errno": -9, "path": target})
				failed = 12
				continue
			}
			delete(s.entries, target)
			s.removed = append(s.removed, target)
			info = append(info, map[string]any{"errno": 0, "path": target})
		}
		s.json(w, map[string]any{"errno": failed, "info": info})
	case "rename":
		var moves []struct {
			Path    string `json:"path"`
			NewName string `json:"newname"`
		}
		if err := json.Unmarshal([]byte(list), &moves); err != nil || len(moves) != 1 {
			s.t.Errorf("stub: rename list %q", list)
		}
		entry := s.entries[moves[0].Path]
		if s.refuseRename || entry == nil {
			s.json(w, map[string]any{"errno": 12, "info": []map[string]any{{"errno": -9, "path": moves[0].Path}}})
			return
		}
		delete(s.entries, moves[0].Path)
		id := entry.id
		at := s.place(path.Join(path.Dir(moves[0].Path), moves[0].NewName), entry)
		s.entries[at].id = id
		s.json(w, map[string]any{"errno": 0, "info": []map[string]any{{"errno": 0, "path": moves[0].Path}}})
	default:
		s.t.Errorf("stub: file manager asked to %q", opera)
	}
}

func (s *teraboxStub) serveDownload(w http.ResponseWriter, q map[string][]string) {
	get := func(k string) string {
		if len(q[k]) == 0 {
			return ""
		}
		return q[k][0]
	}
	want, _ := teraboxSign("sign-three", "sign-one")
	if s.signedBroken || get("sign") != want || get("timestamp") != "1700000000" {
		s.errno(w, 2)
		return
	}
	id := strings.Trim(get("fidlist"), "[]")
	s.json(w, map[string]any{"errno": 0, "dlink": []map[string]any{{"dlink": s.url + "/data/signed/" + id}}})
}

func (s *teraboxStub) serveData(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/data/"), "/")
	if r.Header.Get("User-Agent") != teraboxUserAgent {
		http.Error(w, "not a TeraBox client", http.StatusForbidden)
		return
	}
	for _, e := range s.entries {
		if len(parts) == 2 && strconv.FormatInt(e.id, 10) == parts[1] && !e.dir {
			s.downloadedFrom[parts[0]]++
			body := e.body
			if s.truncate {
				body = []byte(`{"errno":110}`)
			}
			w.Write(body)
			return
		}
	}
	http.NotFound(w, r)
}

// files answers the names in a folder of the stub, sorted.
func (s *teraboxStub) files(dir string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for p, e := range s.entries {
		if path.Dir(p) == dir && !e.dir {
			out = append(out, path.Base(p))
		}
	}
	sort.Strings(out)
	return out
}

func (s *teraboxStub) set(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
}

func (s *teraboxStub) count(route string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[route]
}

func newTestTeraBox(t *testing.T, options map[string]string) (*teraboxProvider, *teraboxStub) {
	t.Helper()
	stub := newTeraboxStub(t)
	server := httptest.NewServer(stub)
	t.Cleanup(server.Close)
	stub.url = server.URL

	restoreDelay := retryDelay
	retryDelay = time.Millisecond
	t.Cleanup(func() { retryDelay = restoreDelay })

	opts := map[string]string{"cookie": "Yabc123", "folder": "sand", "site": server.URL}
	for k, v := range options {
		opts[k] = v
	}
	p, err := New(Config{Kind: KindTeraBox, Name: "terabox", Options: opts})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tb := p.(*teraboxProvider)
	tb.client.locateBase = server.URL
	return tb, stub
}

func TestTeraBoxRoundTrip(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()

	if err := p.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if _, err := p.Get(ctx, "missing-p0.sand"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get of a missing part = %v, want ErrNotFound", err)
	}
	if _, err := p.Stat(ctx, "missing-p0.sand"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Stat of a missing part = %v, want ErrNotFound", err)
	}

	want := []byte("an encrypted part")
	if err := p.Put(ctx, "a-p0.sand", want); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, err := p.Get(ctx, "a-p0.sand")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("Get = %q, %v; want the part back", got, err)
	}
	info, err := p.Stat(ctx, "a-p0.sand")
	if err != nil || info.Size != int64(len(want)) || info.Key != "a-p0.sand" {
		t.Fatalf("Stat = %+v, %v", info, err)
	}

	if err := p.Put(ctx, "b-p0.sand", []byte("another")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	listed, err := p.List(ctx, "a-")
	if err != nil || len(listed) != 1 || listed[0] != (ObjectInfo{Key: "a-p0.sand", Size: int64(len(want))}) {
		t.Fatalf("List(a-) = %+v, %v", listed, err)
	}
	if all, err := p.List(ctx, ""); err != nil || len(all) != 2 {
		t.Fatalf("List = %+v, %v; want both parts", all, err)
	}

	usage, err := p.Usage(ctx)
	if err != nil || usage.Used != int64(len(want)+len("another")) || usage.Total != 1<<40 {
		t.Fatalf("Usage = %+v, %v", usage, err)
	}

	if err := p.Delete(ctx, "a-p0.sand"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := p.Get(ctx, "a-p0.sand"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := p.Delete(ctx, "a-p0.sand"); err != nil {
		t.Fatalf("Delete of a part already gone = %v, want nil", err)
	}

	if got := stub.files("/sand"); len(got) != 1 || got[0] != "b-p0.sand" {
		t.Errorf("the folder holds %v, want b-p0.sand alone", got)
	}
	// The folder was made once, and the page token fetched once, for all of it.
	if n := stub.count("/"); n != 1 {
		t.Errorf("the home page was fetched %d times for its token, want once", n)
	}
}

func TestTeraBoxSendsAPartLargerThanAChunkInPieces(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()

	part := make([]byte, 2*teraboxChunkSize+12345)
	for i := range part {
		part[i] = byte(i * 31)
	}
	if err := p.Put(ctx, "big-p0.sand", part); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if n := stub.count("/rest/2.0/pcs/superfile2"); n != 3 {
		t.Errorf("the part went up in %d pieces, want 3", n)
	}
	got, err := p.Get(ctx, "big-p0.sand")
	if err != nil || !bytes.Equal(got, part) {
		t.Fatalf("Get returned %d bytes, %v; want the %d sent", len(got), err, len(part))
	}
}

// TeraBox does not overwrite: the second file under a name is filed beside
// the first. Put has to leave exactly one, under the key, holding the new
// bytes.
func TestTeraBoxPutReplacesThePartAlreadyUnderTheKey(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()

	if err := p.Put(ctx, "a-p0.sand", []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := p.Put(ctx, "a-p0.sand", []byte("newer bytes")); err != nil {
		t.Fatalf("Put over an existing part: %v", err)
	}
	got, err := p.Get(ctx, "a-p0.sand")
	if err != nil || string(got) != "newer bytes" {
		t.Fatalf("Get = %q, %v; want the new part", got, err)
	}
	if files := stub.files("/sand"); len(files) != 1 || files[0] != "a-p0.sand" {
		t.Errorf("the folder holds %v, want the one part under its key", files)
	}
}

// If the old copy cannot be cleared, the Put fails, the old part is still the
// one under the key, and the new upload is not left behind under a made-up
// name for a listing to report as a key nobody stored.
func TestTeraBoxPutThatCannotReplaceLeavesTheOldPart(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()

	if err := p.Put(ctx, "a-p0.sand", []byte("old")); err != nil {
		t.Fatal(err)
	}
	stub.set(func() { stub.refuseRename = true })
	err := p.Put(ctx, "a-p0.sand", []byte("new"))
	if err == nil {
		t.Fatal("Put reported success though the new part never reached its key")
	}
	if files := stub.files("/sand"); len(files) != 0 {
		t.Errorf("the folder holds %v after a failed replace; the stray upload should be cleared", files)
	}

	// And when it is the delete of the old copy that is refused, nothing has
	// been lost: the old part is where it was.
	p, stub = newTestTeraBox(t, nil)
	if err := p.Put(ctx, "a-p0.sand", []byte("old")); err != nil {
		t.Fatal(err)
	}
	stub.set(func() { stub.refuseDelete = true })
	if err := p.Put(ctx, "a-p0.sand", []byte("new")); err == nil {
		t.Fatal("Put reported success though the old copy could not be cleared")
	}
	stub.set(func() { stub.refuseDelete = false })
	if got, err := p.Get(ctx, "a-p0.sand"); err != nil || string(got) != "old" {
		t.Errorf("Get = %q, %v; want the old part still under the key", got, err)
	}
}

func TestTeraBoxPutFailsWhenTheServiceDoesNotSayWhereThePartWent(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	stub.set(func() { stub.silentCreate = true })
	if err := p.Put(context.Background(), "a-p0.sand", []byte("part")); err == nil {
		t.Fatal("Put succeeded on an answer that names no path; it could not know the key was not taken")
	}
}

func TestTeraBoxPutFailsWhenAPieceDoesNotArriveIntact(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	stub.set(func() { stub.corruptPiece = true })
	err := p.Put(context.Background(), "a-p0.sand", []byte("part"))
	if err == nil || !strings.Contains(err.Error(), "intact") {
		t.Fatalf("Put = %v, want a refusal naming the piece", err)
	}
	if files := stub.files("/sand"); len(files) != 0 {
		t.Errorf("a file was made from a piece that did not match: %v", files)
	}
}

// The lookup by path is a shortcut. With it out of order every answer still
// comes out right, from the listing.
func TestTeraBoxAnswersFromTheListingWhenTheLookupFails(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()
	if err := p.Put(ctx, "a-p0.sand", []byte("part")); err != nil {
		t.Fatal(err)
	}
	stub.set(func() { stub.metaBroken = true })

	if info, err := p.Stat(ctx, "a-p0.sand"); err != nil || info.Size != 4 {
		t.Errorf("Stat = %+v, %v", info, err)
	}
	if got, err := p.Get(ctx, "a-p0.sand"); err != nil || string(got) != "part" {
		t.Errorf("Get = %q, %v", got, err)
	}
	if _, err := p.Stat(ctx, "b-p0.sand"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat of a missing part = %v, want ErrNotFound", err)
	}
}

// Not-found is a claim the vault acts on by rebuilding. When the folder
// cannot be listed there is no telling, and the answer is the error.
func TestTeraBoxDoesNotCallAPartMissingWhenItCannotList(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()
	if err := p.Put(ctx, "a-p0.sand", []byte("part")); err != nil {
		t.Fatal(err)
	}
	stub.set(func() { stub.metaBroken, stub.listErrno = true, 2 })

	if _, err := p.Stat(ctx, "a-p0.sand"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Stat = %v, want an error that is not ErrNotFound", err)
	}
	if _, err := p.Get(ctx, "a-p0.sand"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Get = %v, want an error that is not ErrNotFound", err)
	}
	if _, err := p.List(ctx, ""); err == nil {
		t.Error("List succeeded on a folder that would not list")
	}
}

func TestTeraBoxDeleteReportsARefusal(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()
	if err := p.Put(ctx, "a-p0.sand", []byte("part")); err != nil {
		t.Fatal(err)
	}
	stub.set(func() { stub.refuseDelete = true })
	if err := p.Delete(ctx, "a-p0.sand"); err == nil {
		t.Fatal("Delete reported success over a part still on the account")
	}

	// A refusal that cannot be checked against the folder is still a refusal.
	stub.set(func() { stub.metaBroken, stub.listErrno = true, 2 })
	if err := p.Delete(ctx, "a-p0.sand"); err == nil {
		t.Fatal("Delete reported success with no way to know the part was gone")
	}
}

func TestTeraBoxListWalksEveryPageAndSkipsFolders(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()

	const parts = 2*teraboxPageSize + 37
	stub.set(func() {
		stub.place("/sand", &teraboxStubEntry{dir: true})
		stub.place("/sand/replicas", &teraboxStubEntry{dir: true})
		for i := 0; i < parts; i++ {
			stub.place(fmt.Sprintf("/sand/f%04d-p0.sand", i), &teraboxStubEntry{body: []byte{byte(i)}})
		}
	})

	listed, err := p.List(ctx, "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listed) != parts {
		t.Fatalf("List returned %d parts, want %d", len(listed), parts)
	}
	for _, info := range listed {
		if info.Key == "replicas" {
			t.Error("List reported a folder as a part")
		}
	}

	// A part past the first page is found, and one that is on no page is
	// reported missing only after all of them were read.
	stub.set(func() { stub.metaBroken = true })
	if _, err := p.Stat(ctx, fmt.Sprintf("f%04d-p0.sand", parts-1)); err != nil {
		t.Errorf("Stat of a part on the last page: %v", err)
	}
}

// A service that ignored the page number would hand back the first page for
// ever. That has to be an error, not a short listing.
func TestTeraBoxListFailsWhenPagesRepeat(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	stub.set(func() {
		stub.place("/sand", &teraboxStubEntry{dir: true})
		stub.place("/sand/a-p0.sand", &teraboxStubEntry{body: []byte("a")})
		stub.repeatPages = true
	})
	if _, err := p.List(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "repeats") {
		t.Fatalf("List = %v, want an error about repeated pages", err)
	}
}

func TestTeraBoxRenewsAStalePageToken(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()
	if err := p.Put(ctx, "a-p0.sand", []byte("part")); err != nil {
		t.Fatal(err)
	}
	stub.set(func() { stub.token = "TOKEN1" })
	if _, err := p.Stat(ctx, "a-p0.sand"); err != nil {
		t.Fatalf("Stat after the page token changed: %v", err)
	}
	if n := stub.count("/"); n != 2 {
		t.Errorf("the home page was fetched %d times, want once per token", n)
	}
}

func TestTeraBoxPingSaysWhenTheCookieIsRefused(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	stub.set(func() { stub.badCookie = true })
	err := p.Ping(context.Background())
	if err == nil || !strings.Contains(err.Error(), "cookie") {
		t.Fatalf("Ping = %v, want it to say the cookie was refused", err)
	}
}

func TestTeraBoxRidesOutAProxyError(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()
	stub.set(func() {
		stub.failures["/api/precreate"] = 2
		stub.failures["/rest/2.0/pcs/superfile2"] = 1
		stub.failures["/api/list"] = 1
	})
	if err := p.Put(ctx, "a-p0.sand", []byte("part")); err != nil {
		t.Fatalf("Put through a few 500s: %v", err)
	}
	if files := stub.files("/sand"); len(files) != 1 || files[0] != "a-p0.sand" {
		t.Errorf("the folder holds %v", files)
	}
}

func TestTeraBoxDownloadFallsBackToTheLookupsAddress(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()
	if err := p.Put(ctx, "a-p0.sand", []byte("part")); err != nil {
		t.Fatal(err)
	}

	if _, err := p.Get(ctx, "a-p0.sand"); err != nil {
		t.Fatal(err)
	}
	if stub.downloadedFrom["signed"] != 1 || stub.downloadedFrom["dlink"] != 0 {
		t.Errorf("downloads = %v, want the signed way first", stub.downloadedFrom)
	}

	stub.set(func() { stub.signedBroken = true })
	if got, err := p.Get(ctx, "a-p0.sand"); err != nil || string(got) != "part" {
		t.Fatalf("Get with the signed download refused = %q, %v", got, err)
	}
	if stub.downloadedFrom["dlink"] != 1 {
		t.Errorf("downloads = %v, want the fallback used", stub.downloadedFrom)
	}

	stub.set(func() { stub.dlinkBroken = true })
	if _, err := p.Get(ctx, "a-p0.sand"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Get with no way to the bytes = %v, want an error that is not ErrNotFound", err)
	}
}

func TestTeraBoxRefusesADownloadOfTheWrongSize(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()
	if err := p.Put(ctx, "a-p0.sand", []byte("a part of some length")); err != nil {
		t.Fatal(err)
	}
	stub.set(func() { stub.truncate = true })
	if _, err := p.Get(ctx, "a-p0.sand"); err == nil {
		t.Fatal("Get handed back an error page as if it were the part")
	}
}

func TestTeraBoxRefusesKeysThatNameTheFolder(t *testing.T) {
	p, stub := newTestTeraBox(t, nil)
	ctx := context.Background()
	for _, key := range []string{"", ".", "..", "a/b"} {
		if err := p.Put(ctx, key, []byte("x")); err == nil {
			t.Errorf("Put(%q) was accepted", key)
		}
		if _, err := p.Get(ctx, key); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) = %v, want a refusal", key, err)
		}
		if _, err := p.Stat(ctx, key); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("Stat(%q) = %v, want a refusal", key, err)
		}
		if err := p.Delete(ctx, key); err == nil {
			t.Errorf("Delete(%q) was accepted", key)
		}
	}
	if n := stub.count("/api/filemanager"); n != 0 {
		t.Errorf("a refused key still reached the file manager %d times", n)
	}
}

func TestTeraBoxFolders(t *testing.T) {
	ctx := context.Background()

	// A nested folder is made level by level, once.
	p, stub := newTestTeraBox(t, map[string]string{"folder": "/vault/parts/"})
	if err := p.Put(ctx, "a-p0.sand", []byte("part")); err != nil {
		t.Fatalf("Put into a nested folder: %v", err)
	}
	if err := p.Put(ctx, "b-p0.sand", []byte("part")); err != nil {
		t.Fatal(err)
	}
	if files := stub.files("/vault/parts"); len(files) != 2 {
		t.Errorf("/vault/parts holds %v", files)
	}

	// A blank folder is the root.
	p, stub = newTestTeraBox(t, map[string]string{"folder": "/"})
	if err := p.Put(ctx, "a-p0.sand", []byte("part")); err != nil {
		t.Fatalf("Put into the root: %v", err)
	}
	if files := stub.files("/"); len(files) != 1 {
		t.Errorf("the root holds %v", files)
	}

	// A file where the folder should be is not quietly worked around.
	p, stub = newTestTeraBox(t, nil)
	stub.set(func() { stub.place("/sand", &teraboxStubEntry{body: []byte("a file")}) })
	if err := p.Put(ctx, "a-p0.sand", []byte("part")); err == nil || !strings.Contains(err.Error(), "is a file") {
		t.Errorf("Put = %v, want a refusal naming the file in the way", err)
	}

	for _, folder := range []string{"a/../b", "a//b", "./a"} {
		if _, err := New(Config{Kind: KindTeraBox, Options: map[string]string{"cookie": "x", "folder": folder}}); err == nil {
			t.Errorf("folder %q was accepted", folder)
		}
	}
}

func TestTeraBoxCookie(t *testing.T) {
	for pasted, want := range map[string]string{
		"Yabc123":                                "ndus=Yabc123; lang=en",
		"  Yabc123\n":                            "ndus=Yabc123; lang=en",
		"ndus=Yabc123":                           "ndus=Yabc123; lang=en",
		"csrfToken=x; ndus=Yabc123; browserid=y": "ndus=Yabc123; lang=en",
		"Cookie: lang=en; ndus=Yabc123":          "ndus=Yabc123; lang=en",
		"cookie:ndus=Yabc123;":                   "ndus=Yabc123; lang=en",
	} {
		got, err := teraboxCookie(pasted)
		if err != nil || got != want {
			t.Errorf("teraboxCookie(%q) = %q, %v; want %q", pasted, got, err, want)
		}
	}
	for _, pasted := range []string{"", "   ", "lang=en; browserid=y", "ndus=", "two words", "a\r\nX-Evil: 1", "ndus=a\"b"} {
		if got, err := teraboxCookie(pasted); err == nil {
			t.Errorf("teraboxCookie(%q) = %q, want a refusal", pasted, got)
		}
	}
}

func TestTeraBoxSite(t *testing.T) {
	for option, want := range map[string]string{
		"":                                 "https://www.terabox.com",
		"https://www.1024terabox.com/":     "https://www.1024terabox.com",
		"https://www.terabox.com/main?x=1": "https://www.terabox.com",
		"http://127.0.0.1:8080":            "http://127.0.0.1:8080",
		"http://localhost:8080/":           "http://localhost:8080",
	} {
		got, err := teraboxSite(option)
		if err != nil || got != want {
			t.Errorf("teraboxSite(%q) = %q, %v; want %q", option, got, err, want)
		}
	}
	for _, option := range []string{"http://www.terabox.com", "www.terabox.com", "ftp://terabox.com", "https://user:pw@terabox.com", "https://"} {
		if got, err := teraboxSite(option); err == nil {
			t.Errorf("teraboxSite(%q) = %q, want a refusal", option, got)
		}
	}
}

func TestTeraBoxHostsOfOneDeployment(t *testing.T) {
	for host, want := range map[string]string{
		"www.terabox.com":      "terabox.com",
		"jp-data.terabox.com":  "terabox.com",
		"terabox.com":          "terabox.com",
		"www.terabox.com:8443": "terabox.com:8443",
		"127.0.0.1:9000":       "127.0.0.1:9000",
		"localhost":            "localhost",
	} {
		if got := teraboxDomain(host); got != want {
			t.Errorf("teraboxDomain(%q) = %q, want %q", host, got, want)
		}
	}

	got, err := teraboxRegionHost("https://www.terabox.com", "jp-data")
	if err != nil || got != "https://jp-data.terabox.com" {
		t.Errorf("teraboxRegionHost = %q, %v", got, err)
	}
	for _, label := range []string{"", "evil.example", "a/b", "A", "x@y", "-x"} {
		if got, err := teraboxRegionHost("https://www.terabox.com", label); err == nil {
			t.Errorf("label %q made the host %q", label, got)
		}
	}
}

// An answer that names another host moves the session there, once, and only
// to a host of the same deployment.
func TestTeraBoxMovesToTheHostTheServiceNames(t *testing.T) {
	c := newTeraboxClient("https://www.terabox.com", "ndus=x")
	c.uploadBase = "https://c-jp.terabox.com"

	if c.moveTo("https://www.terabox.com", "") {
		t.Error("moved with no host named")
	}
	if c.moveTo("https://www.terabox.com", "evil.example/") {
		t.Error("moved to something that is not a host label")
	}
	if !c.moveTo("https://www.terabox.com", "ca") {
		t.Fatal("did not move to the host named")
	}
	if site, _ := c.session(); site != "https://ca.terabox.com" || c.region != "ca" || c.uploadBase != "" {
		t.Errorf("after the move: site %q, region %q, upload host %q", site, c.region, c.uploadBase)
	}
	// A second caller refused by the old host finds the move already made.
	if !c.moveTo("https://www.terabox.com", "ca") {
		t.Error("a caller behind the move was not told to try again")
	}
	// Being sent to where it already is would loop.
	if c.moveTo("https://ca.terabox.com", "ca") {
		t.Error("moved to the host it was already on")
	}
}

// The download signature is RC4 of one string under the other, in base64.
// Held to RC4's published test vectors, so the port cannot drift.
func TestTeraBoxSignMatchesKnownAnswers(t *testing.T) {
	for _, v := range []struct{ key, text, hexOut string }{
		{"Key", "Plaintext", "bbf316e8d940af0ad3"},
		{"Wiki", "pedia", "1021bf0420"},
		{"Secret", "Attack at dawn", "45a01f645fc35b383552544b9bf5"},
	} {
		raw, _ := hex.DecodeString(v.hexOut)
		want := base64.StdEncoding.EncodeToString(raw)
		got, err := teraboxSign(v.key, v.text)
		if err != nil || got != want {
			t.Errorf("teraboxSign(%q, %q) = %q, %v; want %q", v.key, v.text, got, err, want)
		}
	}
	if _, err := teraboxSign("", "text"); err == nil {
		t.Error("an empty key was accepted")
	}
}

func TestTeraBoxSpec(t *testing.T) {
	spec, ok := SpecFor(KindTeraBox)
	if !ok {
		t.Fatal("terabox is not registered")
	}
	if spec.OAuth != nil || spec.Local {
		t.Errorf("spec = %+v; TeraBox is a cloud connected by a pasted cookie", spec)
	}
	if _, err := New(Config{Kind: KindTeraBox, Options: map[string]string{}}); err == nil {
		t.Error("an account with no cookie was accepted")
	}

	cfg := Config{Kind: KindTeraBox, Options: map[string]string{"cookie": "Yabc123"}}
	if got := cfg.Redacted().Options["cookie"]; got != RedactedSecret {
		t.Errorf("the cookie left the vault as %q", got)
	}
	if got := cfg.PartsFolder(); got != "sand" {
		t.Errorf("PartsFolder = %q, want the default folder", got)
	}

	// The cookie that is sent is the ndus one alone, whatever was pasted.
	p, stub := newTestTeraBox(t, map[string]string{"cookie": "browserid=zzz; ndus=Yabc123; csrfToken=q"})
	if err := p.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if sent := stub.cookiesSeen["/api/check/login"]; sent != teraboxTestCookie {
		t.Errorf("sent the cookie %q, want %q", sent, teraboxTestCookie)
	}
}

// The cookie is the whole account. It goes to the deployment's own hosts and
// to no other address an answer happens to carry.
func TestTeraBoxKeepsTheCookieOffForeignDownloadHosts(t *testing.T) {
	var sawCookie string
	foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawCookie = r.Header.Get("Cookie")
		w.Write([]byte("bytes"))
	}))
	defer foreign.Close()

	restore := httpClient
	httpClient = foreign.Client()
	defer func() { httpClient = restore }()

	c := newTeraboxClient("https://www.terabox.com", "ndus=secret")
	if _, err := c.fetch(context.Background(), foreign.URL+"/file"); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if sawCookie != "" {
		t.Errorf("the cookie %q was sent to a host outside the deployment", sawCookie)
	}
	if _, err := c.fetch(context.Background(), "javascript:alert(1)"); err == nil {
		t.Error("something that is not an address was fetched")
	}
}
