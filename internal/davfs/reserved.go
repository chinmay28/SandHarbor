package davfs

import (
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

// Names a LOCK has claimed that nothing has been written to yet.
//
// A mounted share writes a new file in three requests: LOCK the name, PUT the
// bytes, UNLOCK. RFC 4918 has the LOCK create an empty file at the name, and
// the library does so by opening the name for writing and closing it — which
// for this filesystem is a whole upload: an empty file cut into parts, a part
// sent to every account it is spread over, and a row in the index. The PUT
// that follows a moment later replaces it, which is a second upload, a second
// row, and the first one's parts erased from every account again. Every file
// copied onto a mount was stored twice and deleted once.
//
// So the empty file is kept here instead: a name, held in memory, that every
// question the library asks about the path answers as an empty file. The PUT
// stores the real thing and the name is let go. Nothing is stored for it
// unless the client turns out to have wanted the empty file — it unlocks
// without writing — and then it is stored at that point, once.
//
// A name held when the server stops is forgotten, and so is one whose lock
// simply ran out (reservationLife). Both are an empty file that was never
// written to, on a share whose lock on it has gone as well.

// reservationLife is how long a name is held with nothing written to it.
// Well past any lock a client takes for the length of a copy; it only has to
// end the ones a client took and never came back for.
const reservationLife = 24 * time.Hour

// reservations is the set of held names in one vault or sub vault, by clean
// path. The zero value is not usable; see newReservations.
type reservations struct {
	mu    sync.Mutex
	names map[string]time.Time

	// now is time.Now, except in tests.
	now func() time.Time
}

func newReservations() *reservations {
	return &reservations{names: map[string]time.Time{}, now: time.Now}
}

// hold claims a name. Holding one already held keeps the time it was first
// claimed, which is the modification time the empty file reports.
func (r *reservations) hold(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expireLocked()
	if _, held := r.names[name]; !held {
		r.names[name] = r.now()
	}
}

// heldAt reports whether a name is held, and since when.
func (r *reservations) heldAt(name string) (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expireLocked()
	at, held := r.names[name]
	return at, held
}

// held reports whether a name is held.
func (r *reservations) held(name string) bool {
	_, held := r.heldAt(name)
	return held
}

// release lets a name go and reports whether it was held.
func (r *reservations) release(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, held := r.names[name]
	delete(r.names, name)
	return held
}

// releaseUnder lets go of a folder's name and every name below it, for a
// folder that is being removed or renamed.
func (r *reservations) releaseUnder(dir string) {
	prefix := strings.TrimSuffix(dir, "/") + "/"
	r.mu.Lock()
	defer r.mu.Unlock()
	for name := range r.names {
		if name == dir || strings.HasPrefix(name, prefix) {
			delete(r.names, name)
		}
	}
}

// move carries a held name to another, keeping its time, and reports whether
// there was one to carry.
func (r *reservations) move(from, to string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	at, held := r.names[from]
	if !held {
		return false
	}
	delete(r.names, from)
	r.names[to] = at
	return true
}

// in lists what is held directly inside a folder, in name order.
func (r *reservations) in(dir string) []reservedInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expireLocked()

	var out []reservedInfo
	for name, at := range r.names {
		if parent, base := split(name); parent == dir && base != "" {
			out = append(out, reservedInfo{name: base, at: at})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// expireLocked drops the names held longer than reservationLife.
func (r *reservations) expireLocked() {
	if len(r.names) == 0 {
		return
	}
	now := r.now()
	for name, at := range r.names {
		if now.Sub(at) > reservationLife {
			delete(r.names, name)
		}
	}
}

// reservedInfo describes a held name: an empty file, last changed when it was
// claimed.
type reservedInfo struct {
	name string
	at   time.Time
}

func (i reservedInfo) Name() string       { return i.name }
func (i reservedInfo) Size() int64        { return 0 }
func (i reservedInfo) Mode() os.FileMode  { return 0o644 }
func (i reservedInfo) ModTime() time.Time { return i.at.UTC() }
func (i reservedInfo) IsDir() bool        { return false }
func (i reservedInfo) Sys() any           { return nil }

// reservedFile is a held name opened: what the library is handed when a LOCK
// creates the file, and what a read of the name gets before anything has been
// written to it. It is empty and stays empty — bytes go in through a PUT,
// which opens the name for writing and gets a real upload.
type reservedFile struct {
	info reservedInfo
}

func newReservedFile(name string, at time.Time) *reservedFile {
	return &reservedFile{info: reservedInfo{name: path.Base(name), at: at}}
}

func (f *reservedFile) Read([]byte) (int, error)           { return 0, io.EOF }
func (f *reservedFile) Seek(int64, int) (int64, error)     { return 0, nil }
func (f *reservedFile) Write([]byte) (int, error)          { return 0, os.ErrPermission }
func (f *reservedFile) Close() error                       { return nil }
func (f *reservedFile) Stat() (os.FileInfo, error)         { return f.info, nil }
func (f *reservedFile) Readdir(int) ([]os.FileInfo, error) { return nil, os.ErrInvalid }
