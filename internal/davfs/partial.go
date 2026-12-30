package davfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
	"golang.org/x/net/webdav"
)

// A PUT with Content-Range: one part of a file, or a question about one. See
// parts.go for why a file is sent this way and for the putting back together;
// this is the requests around it.
//
//	PUT /dav/Films/film.mkv    Content-Range: bytes 0-8388607/4294967296
//	PUT /dav/Films/film.mkv    Content-Range: bytes 8388608-16777215/4294967296
//	...                        one part after another, each starting where the last ended
//
//	PUT /dav/Films/film.mkv    Content-Range: bytes */4294967296    (no body)
//	                           how far has it got — and, if that is all of it, store it
//
// A file whose length is not known yet — a recording still being made — says
// `/*` for the length on each part, and ends with the question, which by then
// can name it.
//
// Every answer about an upload still under way is 202 with Upload-Offset, the
// number of bytes that have arrived, which is where the next part must start:
//
//	202  the part was taken, and more are expected; or, to the question,
//	     how far the file has got (0 when none of it is here). Upload-Offset
//	     equal to the file's whole length means every byte is here and the
//	     file is being stored: ask again (Retry-After says when).
//	201  the last part landed and the file is stored (204 if it replaced one)
//	204  to the question alone: a file of that length is stored at the path
//	409  with Upload-Offset: the part does not start where the file has got to.
//	     Without it: the folder the file is bound for does not exist.
//	400  the range makes no sense, or the part did not arrive whole and was
//	     discarded (Upload-Offset says where the file still is)
//	413  the part, or the file, is larger than this machine takes
//	429  too many files are arriving in parts already
//	502  every byte arrived but the file could not be stored; ask again to
//	     try again
//
// A part that starts at 0 begins the file again, whatever had arrived. DELETE
// on the path gives the upload up.

// partsHeader is how the share says it takes a file in parts, on the answer
// to OPTIONS, and the most one part may hold.
const partsHeader = "Upload-Parts"

// offsetHeader carries how many bytes of the file have arrived.
const offsetHeader = "Upload-Offset"

// contentRange is a PUT's Content-Range, read.
type contentRange struct {
	// start and length are the part's place in the file. Both are zero when
	// query is set.
	start, length int64
	// total is the whole file's length, or -1 for "*": not known yet.
	total int64
	// query is the form with no bytes in it, `bytes */total`: a question
	// about the upload rather than a part of it.
	query bool
}

// parseContentRange reads `bytes first-last/total`, `bytes first-last/*`,
// `bytes */total` and `bytes */*`.
func parseContentRange(header string) (contentRange, error) {
	bad := func() (contentRange, error) {
		return contentRange{}, fmt.Errorf("Content-Range %q is not `bytes first-last/length`", header)
	}

	rest, ok := strings.CutPrefix(strings.TrimSpace(header), "bytes ")
	if !ok {
		return bad()
	}
	span, size, ok := strings.Cut(strings.TrimSpace(rest), "/")
	if !ok {
		return bad()
	}

	out := contentRange{total: -1}
	if size != "*" {
		total, err := strconv.ParseInt(size, 10, 64)
		if err != nil || total < 0 {
			return bad()
		}
		out.total = total
	}
	if span == "*" {
		out.query = true
		return out, nil
	}

	first, last, ok := strings.Cut(span, "-")
	if !ok {
		return bad()
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 {
		return bad()
	}
	end, err := strconv.ParseInt(last, 10, 64)
	if err != nil || end < start {
		return bad()
	}
	out.start, out.length = start, end-start+1
	if out.total >= 0 && end >= out.total {
		return contentRange{}, fmt.Errorf("Content-Range %q runs past the length it gives", header)
	}
	return out, nil
}

// servePartialPut answers a PUT that carries a Content-Range.
func (e *Endpoint) servePartialPut(w http.ResponseWriter, r *http.Request) {
	rng, err := parseContentRange(r.Header.Get("Content-Range"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	raw, ok := stripPrefix(e.opts.Prefix, r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	clean, err := cleanName(raw)
	if err != nil {
		http.Error(w, "that path leaves the share", http.StatusForbidden)
		return
	}
	dir, base := split(clean)
	if base == "" || e.fs.Vault.FolderExists(e.fs.scope, clean) {
		http.Error(w, "that is a folder, not a file", http.StatusMethodNotAllowed)
		return
	}
	if !e.fs.Vault.FolderExists(e.fs.scope, dir) {
		// What a PUT into a folder that is not there is answered with
		// (RFC 4918 §9.7.1): the folder is made first, with MKCOL.
		http.Error(w, "the folder "+dir+" does not exist", http.StatusConflict)
		return
	}

	limit := e.fs.Vault.Tuning().UploadLimit
	tooLarge := func() {
		http.Error(w, fmt.Sprintf(
			"that file is over the %d bytes this machine is set to take in one upload — raise \"Largest upload\" in the machine settings",
			limit), http.StatusRequestEntityTooLarge)
	}
	if limit > 0 && rng.total > limit {
		tooLarge()
		return
	}

	if rng.query {
		if r.ContentLength > 0 {
			http.Error(w, "a Content-Range with no bytes in it is a question, and carries no body", http.StatusBadRequest)
			return
		}
		e.answerProgress(w, r, clean, rng.total)
		return
	}

	if rng.length > maxPartSize {
		http.Error(w, fmt.Sprintf("one part may be at most %d bytes", maxPartSize), http.StatusRequestEntityTooLarge)
		return
	}
	if r.ContentLength >= 0 && r.ContentLength != rng.length {
		http.Error(w, fmt.Sprintf("the body is %d bytes and its Content-Range covers %d", r.ContentLength, rng.length),
			http.StatusBadRequest)
		return
	}
	if limit > 0 && rng.start+rng.length > limit {
		tooLarge()
		return
	}
	if rng.start == 0 && e.lockedByAnother(raw) {
		// A part that begins a file is the moment a PUT would have been
		// refused; a file someone holds a lock on is not started over under
		// them.
		http.Error(w, "that file is locked", http.StatusLocked)
		return
	}

	received, err := e.uploads.write(clean, rng.start, rng.length, rng.total, r.Body, e.fs.Vault.NewSpool)
	var misplaced *errPartOffset
	switch {
	case err == nil:
	case errors.As(err, &misplaced):
		answerOffset(w, http.StatusConflict, received, err.Error())
		return
	case errors.Is(err, errPartShort), errors.Is(err, errPartTooLong), errors.Is(err, errPartTotalChanged):
		answerOffset(w, http.StatusBadRequest, received, err.Error())
		return
	case errors.Is(err, errTooManyPartUploads):
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	default:
		log.Printf("webdav PUT %s: taking a part: %v", clean, err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if rng.total < 0 || received < rng.total {
		answerOffset(w, http.StatusAccepted, received, "")
		return
	}
	e.finishUpload(w, r, clean, rng.total)
}

// answerProgress answers the question a `bytes */total` asks: how far the
// file has got — storing it, if the answer is "all the way".
func (e *Endpoint) answerProgress(w http.ResponseWriter, r *http.Request, clean string, total int64) {
	received, _, storing, ok := e.uploads.progress(clean)
	if !ok {
		// Nothing is arriving. Either nothing ever did, or it all did and
		// was stored: a sender that lost the answer to its last part, or
		// that stopped waiting while the file was being stored, comes back
		// with this question, and a file of the length it names is its file.
		if total >= 0 {
			if entry, err := e.fs.Vault.EntryByPath(e.fs.scope, clean); err == nil && entry.Size == total {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		answerOffset(w, http.StatusAccepted, 0, "")
		return
	}
	if total < 0 || (!storing && received != total) {
		status := http.StatusAccepted
		if total >= 0 && total < received {
			// More is here than the file is now said to hold.
			status = http.StatusConflict
		}
		answerOffset(w, status, received, "")
		return
	}
	e.finishUpload(w, r, clean, total)
}

// finishUpload stores a file whose every byte has arrived, and answers with
// how that went: stored, still being stored, or failed.
func (e *Endpoint) finishUpload(w http.ResponseWriter, r *http.Request, clean string, total int64) {
	dir, base := split(clean)
	_, lookup := e.fs.Vault.EntryByPath(e.fs.scope, clean)
	replaces := lookup == nil

	store := func(ctx context.Context, spool *os.File, size int64) error {
		// Whatever the request says about use, the storing is use too, and
		// outlives the request that began it.
		if e.opts.OnActivity != nil {
			e.opts.OnActivity()
		}
		if _, err := spool.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("rewinding the upload: %w", err)
		}
		// A PUT to a path that already holds a file replaces it, in parts as
		// in one piece.
		entry, _, err := e.fs.Vault.UploadStreamAt(ctx, e.fs.scope, dir, base, spool, size, vault.UploadOptions{Overwrite: true})
		if err != nil {
			return err
		}
		e.fs.stored(clean, entry)
		return nil
	}

	wait := e.storeWait
	if wait <= 0 {
		wait = partStoreWait
	}
	stored, err := e.uploads.finish(r.Context(), clean, total, wait, store)
	var misplaced *errPartOffset
	switch {
	case errors.As(err, &misplaced):
		answerOffset(w, http.StatusConflict, misplaced.Received, err.Error())
	case errors.Is(err, errPartTotalChanged):
		answerOffset(w, http.StatusBadRequest, total, err.Error())
	case errors.Is(err, vault.ErrQuotaExceeded):
		// The folder's storage policy has no room for it: 507, which is what
		// WebDAV calls a quota, and nothing a retry would change.
		w.Header().Set(offsetHeader, strconv.FormatInt(total, 10))
		http.Error(w, "storing "+base+": "+err.Error(), http.StatusInsufficientStorage)
	case err != nil:
		log.Printf("webdav PUT %s: storing the file sent in parts: %v", clean, err)
		w.Header().Set(offsetHeader, strconv.FormatInt(total, 10))
		http.Error(w, "storing "+base+": "+err.Error(), http.StatusBadGateway)
	case !stored:
		w.Header().Set("Retry-After", "5")
		answerOffset(w, http.StatusAccepted, total, "")
	case replaces:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusCreated)
	}
}

// answerOffset answers with how many bytes of the file have arrived, and a
// line of explanation when there is something to explain.
func answerOffset(w http.ResponseWriter, status int, received int64, message string) {
	w.Header().Set(offsetHeader, strconv.FormatInt(received, 10))
	if message == "" {
		w.WriteHeader(status)
		return
	}
	http.Error(w, message, status)
}

// lockedByAnother reports whether a client holds a WebDAV lock on the path
// (the request's own, with the share's prefix taken off). A request that
// names no lock of its own is checked the way the library checks one: by
// trying to take the lock for a moment.
func (e *Endpoint) lockedByAnother(name string) bool {
	now := time.Now()
	token, err := e.dav.LockSystem.Create(now, webdav.LockDetails{Root: name, Duration: -1, ZeroDepth: true})
	if err != nil {
		return errors.Is(err, webdav.ErrLocked)
	}
	_ = e.dav.LockSystem.Unlock(now, token)
	return false
}

// abortUpload gives up the upload bound for a DELETE's path, if there is one,
// and reports whether that was all the DELETE had to do: nothing is stored at
// the path, so there is nothing left for the library to remove, and it would
// answer 404 for a request that did what it was asked.
func (e *Endpoint) abortUpload(w http.ResponseWriter, r *http.Request) bool {
	raw, ok := stripPrefix(e.opts.Prefix, r.URL.Path)
	if !ok {
		return false
	}
	clean, err := cleanName(raw)
	if err != nil {
		return false
	}
	if !e.uploads.abort(clean) {
		return false
	}
	if e.fs.Vault.FolderExists(e.fs.scope, clean) {
		return false
	}
	if _, err := e.fs.Vault.EntryByPath(e.fs.scope, clean); err == nil {
		return false
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}
