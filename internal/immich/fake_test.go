package immich

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLibrary is a Library held in memory: enough of one to hold the
// protocol to its contract without a vault behind it.
type fakeLibrary struct {
	mu     sync.Mutex
	assets map[string]Asset
	bytes  map[string][]byte
	albums map[string]*fakeAlbum
	next   int

	// calls counts what the handler asked for, by method.
	calls map[string]int
	// stored and deleted record what arrived.
	stored  []Upload
	deleted []string
	// quota, when set, is the most the library may hold.
	quota int64
	// pin is the locked folder's PIN, and unlocked the sessions that have
	// given it.
	pin      string
	unlocked map[string]bool
}

// held is the quota as the library reports it, nil when it has none. The
// caller must hold the lock.
func (f *fakeLibrary) held() *Quota {
	if f.quota == 0 {
		return nil
	}
	q := &Quota{Limit: f.quota}
	for _, a := range f.assets {
		q.Used += a.Size
	}
	return q
}

type fakeAlbum struct {
	Album
	items []string
}

func newFakeLibrary() *fakeLibrary {
	return &fakeLibrary{
		assets: map[string]Asset{}, bytes: map[string][]byte{},
		albums: map[string]*fakeAlbum{}, calls: map[string]int{}, unlocked: map[string]bool{},
	}
}

func (f *fakeLibrary) called(name string) {
	f.calls[name]++
}

// add puts an asset in the library and answers with its ID.
func (f *fakeLibrary) add(name string, taken time.Time, body string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", f.next)
	mime := "image/jpeg"
	if strings.HasSuffix(name, ".mp4") {
		mime = "video/mp4"
	}
	f.assets[id] = Asset{
		ID: id, Name: name, Path: "/Photos/" + name, Size: int64(len(body)), MIME: mime,
		Video: mime == "video/mp4", Taken: taken, Added: taken.Add(time.Hour), Checksum: fmt.Sprintf("%x", sha256.Sum256([]byte(body))),
	}
	f.bytes[id] = []byte(body)
	return id
}

// list is a timeline: the locked folder's for a session that has unlocked
// it, and otherwise what is not locked. The caller must hold the lock.
func (f *fakeLibrary) list(ctx context.Context, q Query) ([]Asset, error) {
	var out []Asset
	switch {
	case q.Locked && !f.unlocked[SessionOf(ctx)]:
		return nil, ErrNotElevated
	case q.Album != "":
		a, ok := f.albums[q.Album]
		if !ok {
			return nil, ErrNotFound
		}
		for _, id := range a.items {
			if !f.assets[id].Locked {
				out = append(out, f.assets[id])
			}
		}
	default:
		for _, a := range f.assets {
			if a.Locked == q.Locked {
				out = append(out, a)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Taken.After(out[j].Taken) })
	return out, nil
}

func (f *fakeLibrary) Months(ctx context.Context, q Query) ([]Month, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called("Months")
	assets, err := f.list(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []Month
	for _, a := range assets {
		key := a.Taken.Format("2006-01")
		if n := len(out); n > 0 && out[n-1].Key == key {
			out[n-1].Count++
			continue
		}
		out = append(out, Month{Key: key, Count: 1})
	}
	return out, nil
}

func (f *fakeLibrary) Month(ctx context.Context, key string, q Query) ([]Asset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called("Month")
	assets, err := f.list(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []Asset
	for _, a := range assets {
		if a.Taken.Format("2006-01") == key {
			out = append(out, a)
		}
	}
	return out, nil
}

// seen finds an asset by ID for the session asking: a locked one is there
// only for a session that has unlocked the folder. The caller must hold the
// lock.
func (f *fakeLibrary) seen(ctx context.Context, id string) (Asset, bool) {
	a, ok := f.assets[id]
	return a, ok && (!a.Locked || f.unlocked[SessionOf(ctx)])
}

func (f *fakeLibrary) Asset(ctx context.Context, id string) (Asset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.seen(ctx, id)
	if !ok {
		return Asset{}, ErrNotFound
	}
	return a, nil
}

func (f *fakeLibrary) Find(ctx context.Context, s Search, limit int) ([]Asset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called("Find")
	assets, _ := f.list(ctx, Query{})
	var out []Asset
	for _, a := range assets {
		if strings.Contains(a.Name, s.Name) && strings.Contains(a.Path, s.Path) && len(out) < limit {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeLibrary) Stats(ctx context.Context) (Stats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called("Stats")
	var s Stats
	for _, a := range f.assets {
		if a.Locked {
			continue
		}
		if a.Video {
			s.Videos++
		} else {
			s.Images++
		}
		s.Bytes += a.Size
	}
	s.Quota = f.held()
	return s, nil
}

func (f *fakeLibrary) Picture(ctx context.Context, id string, size Size) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.seen(ctx, id)
	switch {
	case !ok:
		return nil, ErrNotFound
	case a.Video:
		return nil, ErrNoPicture
	case size == Preview:
		return []byte("preview of " + a.Name), nil
	}
	return []byte("thumbnail of " + a.Name), nil
}

func (f *fakeLibrary) Open(ctx context.Context, id string) (io.ReadSeeker, Asset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.seen(ctx, id)
	if !ok {
		return nil, Asset{}, ErrNotFound
	}
	return bytes.NewReader(f.bytes[id]), a, nil
}

func (f *fakeLibrary) Store(ctx context.Context, up Upload) (string, bool, error) {
	body, err := io.ReadAll(up.Body)
	if err != nil {
		return "", false, err
	}
	f.mu.Lock()
	for id, held := range f.bytes {
		if bytes.Equal(held, body) {
			f.mu.Unlock()
			return id, true, nil
		}
	}
	if q := f.held(); q != nil && q.Used+int64(len(body)) > q.Limit {
		f.mu.Unlock()
		return "", false, fmt.Errorf("%w: %s does not fit", ErrQuota, up.Name)
	}
	up.Body = nil
	f.stored = append(f.stored, up)
	f.mu.Unlock()
	if !strings.HasSuffix(up.Name, ".jpg") {
		return "", false, fmt.Errorf("%w: %s is not a picture or a video", ErrInvalid, up.Name)
	}
	return f.add(up.Name, up.Taken, string(body)), false, nil
}

func (f *fakeLibrary) Known(ctx context.Context, sha1s []string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for _, sum := range sha1s {
		for id, a := range f.assets {
			if a.SHA1 == sum {
				out[sum] = id
			}
		}
	}
	return out, nil
}

func (f *fakeLibrary) Snapshot(ctx context.Context) (Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called("Snapshot")
	var assets []Asset
	for _, a := range f.assets {
		assets = append(assets, a)
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Taken.After(assets[j].Taken) })
	snap := Snapshot{Assets: assets, Albums: []AlbumItems{}, Quota: f.held()}
	for _, a := range f.albums {
		snap.Albums = append(snap.Albums, AlbumItems{Album: f.view(a), Items: append([]string{}, a.items...)})
	}
	sort.Slice(snap.Albums, func(i, j int) bool { return snap.Albums[i].ID < snap.Albums[j].ID })
	return snap, nil
}

func (f *fakeLibrary) Delete(ctx context.Context, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range ids {
		delete(f.assets, id)
		delete(f.bytes, id)
	}
	f.deleted = append(f.deleted, ids...)
	return nil
}

func (f *fakeLibrary) view(a *fakeAlbum) Album {
	out := a.Album
	out.Count = len(a.items)
	for _, id := range a.items {
		taken := f.assets[id].Taken
		if out.Oldest.IsZero() || taken.Before(out.Oldest) {
			out.Oldest = taken
		}
		if taken.After(out.Newest) {
			out.Newest = taken
		}
	}
	if out.Cover == "" && len(a.items) > 0 {
		out.Cover = a.items[0]
	}
	return out
}

func (f *fakeLibrary) Albums(ctx context.Context, asset string) ([]Album, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called("Albums")
	out := []Album{}
	for _, a := range f.albums {
		if asset == "" || contains(a.items, asset) {
			out = append(out, f.view(a))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func (f *fakeLibrary) Album(ctx context.Context, id string) (Album, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.albums[id]
	if !ok {
		return Album{}, ErrNotFound
	}
	return f.view(a), nil
}

func (f *fakeLibrary) CreateAlbum(ctx context.Context, name string, assets []string) (Album, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name == "" {
		name = "Untitled"
	}
	for _, a := range f.albums {
		if a.Name == name {
			return Album{}, fmt.Errorf("%w: an album called %s", ErrExists, name)
		}
	}
	f.next++
	id := fmt.Sprintf("a0000000-0000-4000-8000-%012d", f.next)
	when := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	a := &fakeAlbum{Album: Album{ID: id, Name: name, Created: when, Updated: when}, items: append([]string{}, assets...)}
	f.albums[id] = a
	return f.view(a), nil
}

func (f *fakeLibrary) UpdateAlbum(ctx context.Context, id string, change AlbumChange) (Album, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.albums[id]
	if !ok {
		return Album{}, ErrNotFound
	}
	if change.Name != nil {
		a.Name = *change.Name
	}
	if change.Cover != nil {
		a.Cover = *change.Cover
	}
	return f.view(a), nil
}

func (f *fakeLibrary) DeleteAlbum(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.albums[id]; !ok {
		return ErrNotFound
	}
	delete(f.albums, id)
	return nil
}

func (f *fakeLibrary) AddToAlbum(ctx context.Context, id string, assets []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.albums[id]
	if !ok {
		return nil, ErrNotFound
	}
	added := []string{}
	for _, asset := range assets {
		if _, real := f.assets[asset]; real && !contains(a.items, asset) {
			a.items = append(a.items, asset)
			added = append(added, asset)
		}
	}
	return added, nil
}

func (f *fakeLibrary) RemoveFromAlbum(ctx context.Context, id string, assets []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.albums[id]
	if !ok {
		return nil, ErrNotFound
	}
	removed := []string{}
	var kept []string
	for _, item := range a.items {
		if contains(assets, item) {
			removed = append(removed, item)
		} else {
			kept = append(kept, item)
		}
	}
	a.items = kept
	return removed, nil
}

func (f *fakeLibrary) LockState(ctx context.Context) (LockState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := LockState{PIN: f.pin != "", Unlocked: f.unlocked[SessionOf(ctx)]}
	if state.Unlocked {
		state.Until = fakeUnlockedUntil
	}
	return state, nil
}

// fakeUnlockedUntil is when every unlocking of the fake's folder lapses.
var fakeUnlockedUntil = time.Date(2026, 12, 31, 12, 15, 0, 0, time.UTC)

func (f *fakeLibrary) SetPIN(ctx context.Context, current, next string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if current != f.pin {
		return ErrWrongPIN
	}
	f.pin, f.unlocked = next, map[string]bool{}
	return nil
}

func (f *fakeLibrary) RemovePIN(ctx context.Context, pin string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pin != f.pin {
		return ErrWrongPIN
	}
	for _, a := range f.assets {
		if a.Locked {
			return fmt.Errorf("%w: pictures are still locked", ErrInvalid)
		}
	}
	f.pin, f.unlocked = "", map[string]bool{}
	return nil
}

func (f *fakeLibrary) Unlock(ctx context.Context, pin string) (LockState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pin == "" || pin != f.pin {
		return LockState{}, ErrWrongPIN
	}
	f.unlocked[SessionOf(ctx)] = true
	return LockState{PIN: true, Unlocked: true, Until: fakeUnlockedUntil}, nil
}

func (f *fakeLibrary) Lock(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.unlocked, SessionOf(ctx))
	return nil
}

func (f *fakeLibrary) SetLocked(ctx context.Context, ids []string, locked bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.unlocked[SessionOf(ctx)] {
		return ErrNotElevated
	}
	for _, id := range ids {
		if a, ok := f.assets[id]; ok {
			a.Locked = locked
			f.assets[id] = a
		}
	}
	return nil
}

// fakeSessions is one password and the tokens it has opened.
type fakeSessions struct {
	mu       sync.Mutex
	password string
	live     map[string]bool
	inFlight int
	n        int
}

func newFakeSessions(password string) *fakeSessions {
	return &fakeSessions{password: password, live: map[string]bool{}}
}

func (s *fakeSessions) Login(password string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if password != s.password {
		return "", ErrBadLogin
	}
	s.n++
	token := fmt.Sprintf("token-%d", s.n)
	s.live[token] = true
	return token, nil
}

func (s *fakeSessions) Acquire(token string) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live[token] {
		return nil, false
	}
	s.inFlight++
	return func() {
		s.mu.Lock()
		s.inFlight--
		s.mu.Unlock()
	}, true
}

func (s *fakeSessions) Peek(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live[token]
}

func (s *fakeSessions) Logout(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.live, token)
}

// rig is a Handler over fakes, and a signed-in client of it.
type rig struct {
	t        *testing.T
	api      *api
	lib      *fakeLibrary
	sessions *fakeSessions
	handler  http.Handler
	token    string
	missed   []string
}

const rigPassword = "correct horse battery staple"

func newRig(t *testing.T, edit ...func(*Options)) *rig {
	t.Helper()
	r := &rig{t: t, lib: newFakeLibrary(), sessions: newFakeSessions(rigPassword)}
	opts := Options{
		Library: r.lib, Sessions: r.sessions, Build: "SAND Vault test", OwnerName: "SAND Vault v2026.12.1",
		Images: []string{".jpg"}, Videos: []string{".mp4"},
		Logf: func(format string, args ...any) { r.missed = append(r.missed, fmt.Sprintf(format, args...)) },
	}
	for _, e := range edit {
		e(&opts)
	}
	r.api = newAPI(opts)
	r.handler = r.api.handler()
	token, err := r.sessions.Login(rigPassword)
	if err != nil {
		t.Fatal(err)
	}
	r.token = token
	return r
}

// do sends a request as the signed-in app would, with the token in a header.
func (r *rig) do(method, path string, body io.Reader, headers ...string) *httptest.ResponseRecorder {
	r.t.Helper()
	req := httptest.NewRequest(method, path, body)
	req.Header.Set(headerUserToken, r.token)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	r.handler.ServeHTTP(w, req)
	return w
}

func (r *rig) json(method, path, body string) *httptest.ResponseRecorder {
	r.t.Helper()
	return r.do(method, path, strings.NewReader(body), "Content-Type", "application/json")
}
