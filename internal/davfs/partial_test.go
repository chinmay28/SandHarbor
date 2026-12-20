package davfs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// newShare is the vault's share as one endpoint, so that the parts of a file
// sent over several requests meet.
func newShare(t *testing.T, v *vault.Vault) *Endpoint {
	t.Helper()
	h, err := Handler(v, Options{Prefix: "/dav"})
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	return h
}

// ask sends one request to a share. contentRange, when not empty, makes a PUT
// a part or a question.
func ask(h http.Handler, method, path string, body []byte, contentRange string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.SetBasicAuth("anyone", testPassword)
	if contentRange != "" {
		req.Header.Set("Content-Range", contentRange)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// part sends bytes [start, start+len(body)) of a file total bytes long; a
// total below zero is a length not known yet.
func part(h http.Handler, path string, start int64, body []byte, total int64) *httptest.ResponseRecorder {
	size := "*"
	if total >= 0 {
		size = strconv.FormatInt(total, 10)
	}
	return ask(h, "PUT", path, body, fmt.Sprintf("bytes %d-%d/%s", start, start+int64(len(body))-1, size))
}

// question asks how far a file has got.
func question(h http.Handler, path string, total int64) *httptest.ResponseRecorder {
	size := "*"
	if total >= 0 {
		size = strconv.FormatInt(total, 10)
	}
	return ask(h, "PUT", path, nil, "bytes */"+size)
}

// wantOffset checks an answer's status and the Upload-Offset it carries.
func wantOffset(t *testing.T, what string, w *httptest.ResponseRecorder, status int, offset int64) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("%s = %d (%s), want %d", what, w.Code, strings.TrimSpace(w.Body.String()), status)
	}
	if got := w.Header().Get(offsetHeader); got != strconv.FormatInt(offset, 10) {
		t.Fatalf("%s: Upload-Offset = %q, want %d", what, got, offset)
	}
}

// awaitStored asks about a file whose last part has been sent until it is
// stored, for a share on which the storing is not waited for.
func awaitStored(t *testing.T, h http.Handler, path string, total int64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		w := question(h, path, total)
		switch w.Code {
		case http.StatusCreated, http.StatusNoContent:
			return
		case http.StatusAccepted:
			time.Sleep(5 * time.Millisecond)
		default:
			t.Fatalf("asking after %s = %d (%s)", path, w.Code, strings.TrimSpace(w.Body.String()))
		}
	}
	t.Fatalf("%s was never stored", path)
}

// A film sent a part at a time is the film, stored the way a PUT of the whole
// of it would have been — and nothing is at the path until the last part.
func TestAFileSentInPartsIsStoredWhole(t *testing.T) {
	v := newTestVault(t)
	h := newShare(t, v)
	body := payload(25_000)
	total := int64(len(body))

	wantOffset(t, "the first part", part(h, "/dav/film.mkv", 0, body[:10_000], total), http.StatusAccepted, 10_000)
	wantOffset(t, "the second part", part(h, "/dav/film.mkv", 10_000, body[10_000:20_000], total), http.StatusAccepted, 20_000)
	if _, err := v.EntryByPath(vault.MainScope, "/film.mkv"); err == nil {
		t.Fatal("a file with parts still to come is already in the vault")
	}

	if w := part(h, "/dav/film.mkv", 20_000, body[20_000:], total); w.Code != http.StatusCreated {
		t.Fatalf("the last part = %d (%s), want 201", w.Code, w.Body.String())
	}
	entry, err := v.EntryByPath(vault.MainScope, "/film.mkv")
	if err != nil {
		t.Fatalf("EntryByPath: %v", err)
	}
	if !entry.Chunked() || entry.Size != total {
		t.Errorf("stored chunked %v, %d bytes; want chunked, %d", entry.Chunked(), entry.Size, total)
	}
	if got := stored(t, v, "/film.mkv"); !bytes.Equal(got, body) {
		t.Error("the file did not come back as its parts went in")
	}

	// And it reads back over the share like any other.
	if w := ask(h, "GET", "/dav/film.mkv", nil, ""); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), body) {
		t.Errorf("GET = %d, %d bytes", w.Code, w.Body.Len())
	}
}

// A file sent in parts replaces the one at its path only once it is all
// here. The library, left to it, stored the first part in place of the file.
func TestAFileSentInPartsReplacesOnlyOnceWhole(t *testing.T) {
	v := newTestVault(t)
	h := newShare(t, v)
	original := payload(5000)
	if _, _, err := v.Upload(context.Background(), vault.MainScope, "/", "keep.bin", original, vault.UploadOptions{}); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	replacement := bytes.Repeat([]byte("new "), 500)

	wantOffset(t, "the first part", part(h, "/dav/keep.bin", 0, replacement[:1500], 2000), http.StatusAccepted, 1500)
	if got := stored(t, v, "/keep.bin"); !bytes.Equal(got, original) {
		t.Fatal("a part changed the file before the rest of it arrived")
	}

	if w := part(h, "/dav/keep.bin", 1500, replacement[1500:], 2000); w.Code != http.StatusNoContent {
		t.Fatalf("the last part = %d (%s), want 204: it replaced a file", w.Code, w.Body.String())
	}
	if got := stored(t, v, "/keep.bin"); !bytes.Equal(got, replacement) {
		t.Error("the file was not replaced by what was sent")
	}
}

// A recording still being made has no length to give: its parts say `/*`, and
// it ends with the question, which by then can name the length.
func TestAFileOfUnknownLengthEndsWithTheQuestion(t *testing.T) {
	v := newTestVault(t)
	h := newShare(t, v)
	body := payload(9000)

	wantOffset(t, "the first part", part(h, "/dav/live.ts", 0, body[:4000], -1), http.StatusAccepted, 4000)
	wantOffset(t, "the second part", part(h, "/dav/live.ts", 4000, body[4000:], -1), http.StatusAccepted, 9000)
	wantOffset(t, "a question that names no length", question(h, "/dav/live.ts", -1), http.StatusAccepted, 9000)
	wantOffset(t, "ending it short of what is here", question(h, "/dav/live.ts", 8000), http.StatusConflict, 9000)
	wantOffset(t, "ending it past what is here", question(h, "/dav/live.ts", 9500), http.StatusAccepted, 9000)

	if w := question(h, "/dav/live.ts", 9000); w.Code != http.StatusCreated {
		t.Fatalf("ending it = %d (%s), want 201", w.Code, w.Body.String())
	}
	if got := stored(t, v, "/live.ts"); !bytes.Equal(got, body) {
		t.Error("the recording did not come back as it went in")
	}
}

// The question says where the next part starts: 0 when nothing is here, and
// "stored" once a file of the length it names is.
func TestTheQuestionSaysHowFarAFileHasGot(t *testing.T) {
	v := newTestVault(t)
	h := newShare(t, v)
	body := payload(3000)

	wantOffset(t, "before anything is sent", question(h, "/dav/a.bin", 3000), http.StatusAccepted, 0)
	part(h, "/dav/a.bin", 0, body[:1000], 3000)
	wantOffset(t, "part-way", question(h, "/dav/a.bin", 3000), http.StatusAccepted, 1000)

	part(h, "/dav/a.bin", 1000, body[1000:], 3000)
	if w := question(h, "/dav/a.bin", 3000); w.Code != http.StatusNoContent {
		t.Fatalf("after it is stored = %d, want 204", w.Code)
	}
	// A file of another length at the path is not the sender's file.
	wantOffset(t, "asking about another length", question(h, "/dav/a.bin", 4000), http.StatusAccepted, 0)

	if w := ask(h, "PUT", "/dav/a.bin", []byte("x"), "bytes */3000"); w.Code != http.StatusBadRequest {
		t.Errorf("a question with a body = %d, want 400", w.Code)
	}
}

// A part out of place is refused, and the refusal says where the file is —
// which is how a sender whose last answer was lost learns the part landed.
func TestAPartOutOfPlaceIsAConflictThatSaysWhere(t *testing.T) {
	v := newTestVault(t)
	h := newShare(t, v)
	body := payload(3000)

	part(h, "/dav/a.bin", 0, body[:1000], 3000)
	wantOffset(t, "the same part again", part(h, "/dav/a.bin", 500, body[500:1000], 3000), http.StatusConflict, 1000)
	wantOffset(t, "a part that skips ahead", part(h, "/dav/a.bin", 2000, body[2000:], 3000), http.StatusConflict, 1000)
	wantOffset(t, "a later part of a file never begun", part(h, "/dav/b.bin", 1000, body[1000:2000], 3000), http.StatusConflict, 0)
	wantOffset(t, "a part giving another length", part(h, "/dav/a.bin", 1000, body[1000:2000], 9000), http.StatusBadRequest, 1000)

	part(h, "/dav/a.bin", 1000, body[1000:2000], 3000)
	if w := part(h, "/dav/a.bin", 2000, body[2000:], 3000); w.Code != http.StatusCreated {
		t.Fatalf("the last part = %d", w.Code)
	}
	if got := stored(t, v, "/a.bin"); !bytes.Equal(got, body) {
		t.Error("the refused parts left something of themselves in the file")
	}
}

// A part whose body is cut off is discarded whole, so the sender repeats that
// part and no other.
func TestAPartCutOffIsDiscarded(t *testing.T) {
	v := newTestVault(t)
	h := newShare(t, v)
	body := payload(3000)
	part(h, "/dav/a.bin", 0, body[:1000], 3000)

	// A chunked body, which is the only kind that can come up short without
	// the request saying so: the range promises 1000 bytes and 400 arrive.
	req := httptest.NewRequest("PUT", "/dav/a.bin", io.NopCloser(bytes.NewReader(body[1000:1400])))
	req.ContentLength = -1
	req.SetBasicAuth("anyone", testPassword)
	req.Header.Set("Content-Range", "bytes 1000-1999/3000")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	wantOffset(t, "a part cut off", w, http.StatusBadRequest, 1000)

	// A body that is not the length its range covers is refused unread.
	w = ask(h, "PUT", "/dav/a.bin", body[1000:1400], "bytes 1000-1999/3000")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("a body shorter than its range = %d, want 400", w.Code)
	}

	part(h, "/dav/a.bin", 1000, body[1000:2000], 3000)
	part(h, "/dav/a.bin", 2000, body[2000:], 3000)
	if got := stored(t, v, "/a.bin"); !bytes.Equal(got, body) {
		t.Error("the part that was cut off left something of itself in the file")
	}
}

func TestContentRangeIsRead(t *testing.T) {
	good := map[string]contentRange{
		"bytes 0-99/1000":    {start: 0, length: 100, total: 1000},
		"bytes 900-999/1000": {start: 900, length: 100, total: 1000},
		"bytes 5-5/*":        {start: 5, length: 1, total: -1},
		"bytes */1000":       {total: 1000, query: true},
		"bytes */0":          {total: 0, query: true},
		"bytes */*":          {total: -1, query: true},
		" bytes  0-0/1 ":     {start: 0, length: 1, total: 1},
	}
	for header, want := range good {
		got, err := parseContentRange(header)
		if err != nil || got != want {
			t.Errorf("%q = %+v, %v; want %+v", header, got, err, want)
		}
	}

	for _, header := range []string{
		"", "bytes", "bytes 0-99", "items 0-99/1000", "bytes 99-0/1000", "bytes -5-9/1000",
		"bytes 0-1000/1000", "bytes 0-99/-1", "bytes a-b/c", "bytes 0-/100", "bytes 0-99/1e3",
	} {
		if got, err := parseContentRange(header); err == nil {
			t.Errorf("%q was read as %+v", header, got)
		}
	}

	h := newShare(t, newTestVault(t))
	if w := ask(h, "PUT", "/dav/a.bin", []byte("x"), "bytes 9-0/5"); w.Code != http.StatusBadRequest {
		t.Errorf("a range that makes no sense = %d, want 400", w.Code)
	}
}

// What a PUT of the whole file is refused for, a part is refused for.
func TestAPartIsRefusedWhereAPutWouldBe(t *testing.T) {
	v := newTestVault(t)
	h := newShare(t, v)
	if err := v.Mkdir(vault.MainScope, "/Films"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}

	w := part(h, "/dav/Nowhere/a.bin", 0, payload(10), 10)
	if w.Code != http.StatusConflict || w.Header().Get(offsetHeader) != "" {
		t.Errorf("into a folder that is not there = %d, Upload-Offset %q; want 409 and none",
			w.Code, w.Header().Get(offsetHeader))
	}
	if w := part(h, "/dav/Films", 0, payload(10), 10); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("onto a folder = %d, want 405", w.Code)
	}
	if w := part(h, "/dav/", 0, payload(10), 10); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("onto the share itself = %d, want 405", w.Code)
	}

	// Too large a part is refused by what it says, before any of it is read.
	huge := fmt.Sprintf("bytes 0-%d/*", int64(maxPartSize))
	if w := ask(h, "PUT", "/dav/a.bin", nil, huge); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a part over the limit = %d, want 413", w.Code)
	}
	if limit := v.Tuning().UploadLimit; limit > 0 {
		over := fmt.Sprintf("bytes 0-9/%d", limit+1)
		if w := ask(h, "PUT", "/dav/a.bin", payload(10), over); w.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("a file over the machine's limit = %d, want 413", w.Code)
		}
	}
	if n := h.uploads.count(); n != 0 {
		t.Errorf("%d uploads were begun by requests that were refused", n)
	}
}

// A file someone holds a lock on is not started over under them.
func TestAPartDoesNotBeginALockedFile(t *testing.T) {
	v := newTestVault(t)
	h := newShare(t, v)

	lock := httptest.NewRequest("LOCK", "/dav/held.bin", strings.NewReader(
		`<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockinfo>`))
	lock.SetBasicAuth("anyone", testPassword)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, lock)
	if w.Code != http.StatusOK && w.Code != http.StatusCreated {
		t.Fatalf("LOCK = %d", w.Code)
	}

	if w := part(h, "/dav/held.bin", 0, payload(10), 100); w.Code != http.StatusLocked {
		t.Errorf("a part beginning a locked file = %d, want 423", w.Code)
	}
	wantOffset(t, "beside it", part(h, "/dav/free.bin", 0, payload(10), 100), http.StatusAccepted, 10)
}

// DELETE on a path a file is arriving at gives the upload up.
func TestDeleteGivesAnUploadUp(t *testing.T) {
	v := newTestVault(t)
	h := newShare(t, v)
	part(h, "/dav/a.bin", 0, payload(1000), 3000)

	if w := ask(h, "DELETE", "/dav/a.bin", nil, ""); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204", w.Code)
	}
	wantOffset(t, "after giving it up", question(h, "/dav/a.bin", 3000), http.StatusAccepted, 0)
	if w := ask(h, "DELETE", "/dav/a.bin", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("DELETE with nothing there = %d, want 404", w.Code)
	}

	// With a file stored at the path as well, both go.
	if _, _, err := v.Upload(context.Background(), vault.MainScope, "/", "b.bin", payload(50), vault.UploadOptions{}); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	part(h, "/dav/b.bin", 0, payload(1000), 3000)
	if w := ask(h, "DELETE", "/dav/b.bin", nil, ""); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE of a file with an upload over it = %d", w.Code)
	}
	if _, err := v.EntryByPath(vault.MainScope, "/b.bin"); err == nil {
		t.Error("the stored file outlived its DELETE")
	}
	if n := h.uploads.count(); n != 0 {
		t.Errorf("%d uploads left", n)
	}
}

// OPTIONS says parts are taken, so a sender can ask before it sends one to a
// server that would store it as the whole file.
func TestOptionsSaysPartsAreTaken(t *testing.T) {
	h := newShare(t, newTestVault(t))
	w := ask(h, "OPTIONS", "/dav/", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("OPTIONS = %d", w.Code)
	}
	if got, want := w.Header().Get(partsHeader), "max-size="+strconv.Itoa(maxPartSize); got != want {
		t.Errorf("%s = %q, want %q", partsHeader, got, want)
	}
	if !strings.Contains(w.Header().Get("DAV"), "1") {
		t.Errorf("DAV = %q: the library's own answer was lost", w.Header().Get("DAV"))
	}
}

// A sender does not hold a request open for as long as storing takes: it is
// told every byte is here, and asks again.
func TestTheLastPartDoesNotWaitOutTheStoring(t *testing.T) {
	v := newTestVault(t)
	h := newShare(t, v)
	h.storeWait = time.Nanosecond
	body := payload(20_000)

	part(h, "/dav/a.bin", 0, body[:10_000], 20_000)
	w := part(h, "/dav/a.bin", 10_000, body[10_000:], 20_000)
	switch w.Code {
	case http.StatusAccepted:
		wantOffset(t, "the last part, not waited for", w, http.StatusAccepted, 20_000)
		if w.Header().Get("Retry-After") == "" {
			t.Error("a file still being stored does not say when to ask again")
		}
	case http.StatusCreated:
		// Stored before the answer was written, which a fast disk allows.
	default:
		t.Fatalf("the last part = %d (%s)", w.Code, w.Body.String())
	}

	awaitStored(t, h, "/dav/a.bin", 20_000)
	if got := stored(t, v, "/a.bin"); !bytes.Equal(got, body) {
		t.Error("the file did not come back as it went in")
	}
	if h.InFlight() != 0 {
		t.Errorf("InFlight = %d once the storing is over", h.InFlight())
	}
}

// Locking takes the keys away: what has arrived is plaintext on the disk
// with nothing left to store it with, and goes.
func TestStopUploadsRemovesWhatHadArrived(t *testing.T) {
	v := newTestVault(t)
	h := newShare(t, v)
	part(h, "/dav/a.bin", 0, payload(1000), 3000)
	part(h, "/dav/b.bin", 0, payload(1000), -1)

	h.StopUploads()
	if n := h.uploads.count(); n != 0 {
		t.Fatalf("%d uploads left", n)
	}
	wantOffset(t, "after the stop", question(h, "/dav/a.bin", 3000), http.StatusAccepted, 0)
	wantOffset(t, "the next part of a stopped upload", part(h, "/dav/a.bin", 1000, payload(1000), 3000), http.StatusConflict, 0)
}

// A sub vault answers under its label and under its ID, and a file arriving
// in parts is one file whichever of them each part is sent to — into that sub
// vault, and nowhere else.
func TestPartsMeetAcrossASubVaultsTwoNames(t *testing.T) {
	v, sub := twoVaults(t)
	subs := SubVaultHandler(v, Options{Prefix: "/sub"})
	scope := vault.Scope(sub.ID)
	body := payload(6000)

	send := func(path string, start int64, chunk []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest("PUT", path, bytes.NewReader(chunk))
		req.SetBasicAuth("anyone", subPassword)
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+int64(len(chunk))-1, len(body)))
		w := httptest.NewRecorder()
		subs.ServeHTTP(w, req)
		return w
	}

	wantOffset(t, "the first part, by label", send("/sub/Taxes/Papers/scan.pdf", 0, body[:3000]), http.StatusAccepted, 3000)
	if w := send("/sub/"+sub.ID+"/Papers/scan.pdf", 3000, body[3000:]); w.Code != http.StatusCreated {
		t.Fatalf("the last part, by ID = %d (%s)", w.Code, w.Body.String())
	}

	entry, err := v.EntryByPath(scope, "/Papers/scan.pdf")
	if err != nil {
		t.Fatalf("the file is not in the sub vault: %v", err)
	}
	if entry.Size != int64(len(body)) {
		t.Errorf("stored %d bytes, want %d", entry.Size, len(body))
	}
	if _, err := v.EntryByPath(vault.MainScope, "/Papers/scan.pdf"); err == nil {
		t.Error("a file sent to a sub vault's share landed in the main vault")
	}

	// Stopping one sub vault's uploads leaves no part of them behind.
	wantOffset(t, "another file begun", send("/sub/Taxes/Papers/more.pdf", 0, body[:3000]), http.StatusAccepted, 3000)
	subs.StopUploadsIn(sub.ID)
	wantOffset(t, "after the stop", send("/sub/Taxes/Papers/more.pdf", 3000, body[3000:]), http.StatusConflict, 0)
}
