package server

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/chinmay28/SandHarbor/internal/gallery"
	"github.com/chinmay28/SandHarbor/internal/immich"
	"github.com/chinmay28/SandHarbor/internal/thumb"
	"github.com/chinmay28/SandHarbor/internal/vault"
	"github.com/chinmay28/SandHarbor/internal/version"
)

// The vault as Immich's clients see it.
//
// internal/immich speaks Immich's protocol and knows nothing of the vault;
// this file is the other half: the library that package asks for, answered
// from SAND Gallery's. Nothing is kept twice. The timeline is the gallery's
// timeline, an album is a gallery album, an upload is filed where the gallery
// would file it, and a thumbnail is the vault's own. A picture sent from the
// Immich app and one sent from SAND Gallery end up in the same folder and on
// both timelines.
//
// It is served on a listener of its own (Server.ImmichPort): Immich's clients
// expect the API at /api on the address they are given and the page at the
// root, and both are SAND Vault's on the main one.

// defaultGalleryHome is where a gallery is set up when the first thing to ask
// for one is an Immich client, which has no way to be asked where the photos
// are: the folder SAND Gallery itself suggests.
const defaultGalleryHome = "/Photos"

// immichScope is the vault an Immich client sees: the main one. A sub vault
// has its own password and would be its own sign-in.
const immichScope = vault.Scope("")

// immichAlbumSpace is the namespace album IDs are hashed under to make the
// UUIDs Immich requires of them. Any fixed value will do; it must not change.
var immichAlbumSpace = uuid.MustParse("5a4e4400-0000-4000-8000-00000000a1b0")

// immichShows reports whether a file is one of the timeline's as an Immich
// client sees it: one that is not restricted. A restricted picture is in
// Immich's locked folder instead (immich_locked.go) — sent to a phone's copy
// of the library by name and date, marked locked, and otherwise there only
// for a session that has given the PIN: not on the timeline, in an album, a
// search or a count, and not by ID. That does not depend on whether
// restricted files are open in SAND Vault's page: opening them there is for
// whoever is sitting at it, and a phone that was shown them in the meantime
// would keep what it was shown. A file that cannot be asked about is not
// shown either.
//
// One more thing is said of them to any session: that their bytes are held,
// to a client that sends those very bytes or their checksum (Store, Known).
// The other answer would be a second copy of the file, unrestricted, on the
// timeline.
func immichShows(v *vault.Vault, id string) bool {
	restricted, err := v.Restricted(id)
	return err == nil && !restricted
}

// immichItems is the gallery's timeline as Immich divides it: the pictures
// that are not restricted, or, for locked, the ones that are.
func immichItems(v *vault.Vault, home string, folders []string, locked bool) []gallery.Item {
	items := galleryItems(v, immichScope, home, folders)
	shown := items[:0]
	for _, it := range items {
		if restricted, err := v.Restricted(it.ID); err == nil && restricted == locked {
			shown = append(shown, it)
		}
	}
	return shown
}

// immichResolver finds the file an album's reference points at, unless it is
// a restricted one: nothing in Immich's locked folder is in an album, so an
// album lists, and counts, only the rest. SAND Gallery's album keeps it.
func immichResolver(v *vault.Vault, home string) func(gallery.Ref) (gallery.Item, bool) {
	find := resolver(v, immichScope, home)
	return func(r gallery.Ref) (gallery.Item, bool) {
		it, ok := find(r)
		return it, ok && immichShows(v, it.ID)
	}
}

// albumUUID is a gallery album's ID as Immich is given it.
func albumUUID(id string) string {
	return uuid.NewSHA1(immichAlbumSpace, []byte(id)).String()
}

// immichSessions is who may ask: the vault's own sessions, opened with the
// vault's password. A session opened here idles out and locks the vault
// exactly as one opened in SAND Vault's page does.
type immichSessions struct{ s *Server }

func (a immichSessions) Login(password string) (string, error) {
	v, err := a.s.Vault()
	if err != nil {
		return "", err
	}
	if err := v.Unlock(password); err != nil {
		if errors.Is(err, vault.ErrWrongPassword) {
			return "", immich.ErrBadLogin
		}
		return "", err
	}
	a.s.syncAfterUnlock(v)
	// On the server's own timeout, not the one chosen in Vault settings:
	// Immich's phone app is signed out when its session lapses, and a
	// server set up for it was started with a long --idle-timeout for that
	// reason. A shorter Auto-lock chosen on the page is about a browser
	// somebody walked away from, and does not reach here. See autolock.go.
	return a.s.sessions.issuePinned(a.s.serverIdleTimeout())
}

func (a immichSessions) unlocked() bool {
	v, err := a.s.Vault()
	return err == nil && v.Unlocked()
}

func (a immichSessions) Acquire(token string) (func(), bool) {
	release, ok := a.s.sessions.acquire(token)
	if !ok {
		return nil, false
	}
	if !a.unlocked() {
		release()
		return nil, false
	}
	return release, true
}

func (a immichSessions) Peek(token string) bool {
	return a.s.sessions.peek(token) && a.unlocked()
}

// Logout ends this session and no other, and with it what the session had
// unlocked. The vault stays open for whoever else is signed in, and locks
// itself when nobody is.
func (a immichSessions) Logout(token string) {
	a.s.immichLocks.drop(token)
	a.s.sessions.revoke(token)
}

// immichLibrary answers immich.Library from the vault.
type immichLibrary struct {
	s *Server
	// zone is the time zone a picture's day is read in. Immich files a
	// picture under the day it was taken where it was taken; the vault keeps
	// the instant and not the place, so the machine's own zone stands in.
	zone *time.Location

	shapes shapeCache
	// drawing bounds how many pictures are being drawn from their originals
	// at once: each is a whole file fetched and decoded.
	drawing chan struct{}
	// undrawable is the files a failure to draw has been logged for.
	undrawable sync.Map
}

func newImmichLibrary(s *Server) *immichLibrary {
	return &immichLibrary{s: s, zone: time.Local, drawing: make(chan struct{}, 2)}
}

// shapeCache remembers what is known of the shape of pictures. Their
// proportions are read off their thumbnails, which keep them, and that costs
// no cloud a request once a folder's pack is in memory. Their size in pixels
// is known only for a picture the server has had whole — one it took as an
// upload, or drew a picture of — and is forgotten when the server stops:
// nothing in the vault records it.
type shapeCache struct {
	mu    sync.Mutex
	known map[string]shape
}

type shape struct {
	// hash is the file's checksum when the shape was read: a file replaced
	// under the same ID is read again.
	hash string
	// ratio is width over height; w and h are the size in pixels, or zero.
	ratio float64
	w, h  int
	// length is how long a video runs, or zero.
	length time.Duration
}

func (c *shapeCache) get(id, hash string) (shape, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.known[id]
	return s, ok && s.hash == hash
}

// put remembers a shape, keeping a size already known over a ratio alone.
func (c *shapeCache) put(id string, s shape) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known == nil {
		c.known = map[string]shape{}
	}
	if old, ok := c.known[id]; ok && old.hash == s.hash {
		if old.w > 0 && s.w == 0 {
			return
		}
		if s.length == 0 {
			s.length = old.length
		}
	}
	c.known[id] = s
}

// immichError puts a vault's error in the terms the protocol has a status
// for.
func immichError(err error) error {
	var refused *libraryChangeError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, vault.ErrLocked):
		return immich.ErrLocked
	case errors.Is(err, vault.ErrQuotaExceeded):
		return fmt.Errorf("%w: %v", immich.ErrQuota, err)
	case errors.Is(err, gallery.ErrNoAlbum):
		return immich.ErrNotFound
	case errors.Is(err, gallery.ErrAlbumExists):
		return fmt.Errorf("%w: %v", immich.ErrExists, err)
	case errors.As(err, &refused):
		return fmt.Errorf("%w: %v", immich.ErrInvalid, err)
	}
	return err
}

// library reads the gallery's Library. One that has not been set up is
// answered with the one that would be: an Immich client shows /Photos
// before anything has been written.
func (l *immichLibrary) library(ctx context.Context) (*vault.Vault, *gallery.Library, string, error) {
	v, lib, home, _, err := l.load(ctx)
	return v, lib, home, err
}

// load is library, saying also whether the gallery has been set up.
func (l *immichLibrary) load(ctx context.Context) (v *vault.Vault, lib *gallery.Library, home string, setUp bool, err error) {
	if v, err = l.s.Vault(); err != nil {
		return nil, nil, "", false, err
	}
	if !v.Unlocked() {
		return nil, nil, "", false, immich.ErrLocked
	}
	l.s.gallery.mu.Lock()
	lib, home, err = l.s.loadLibrary(ctx, v, immichScope)
	l.s.gallery.mu.Unlock()
	if err != nil {
		return nil, nil, "", false, immichError(err)
	}
	if lib == nil {
		return v, gallery.NewLibrary(defaultGalleryHome), defaultGalleryHome, false, nil
	}
	l.s.immichSums.load(ctx, v, home)
	return v, lib, home, true, nil
}

// edit changes the gallery's Library, setting the gallery up in /Photos if
// this is the first write to it.
func (l *immichLibrary) edit(ctx context.Context, change func(v *vault.Vault, lib *gallery.Library) error) (*vault.Vault, *gallery.Library, string, error) {
	v, err := l.s.Vault()
	if err != nil {
		return nil, nil, "", err
	}
	lib, home, err := l.s.editLibrary(ctx, v, immichScope,
		func() (*gallery.Library, string, error) {
			lib := gallery.NewLibrary(defaultGalleryHome)
			return lib, defaultGalleryHome, v.Mkdirs(immichScope, []string{lib.Settings.UploadRoot})
		},
		func(lib *gallery.Library) error { return change(v, lib) })
	return v, lib, home, immichError(err)
}

// asset is a vault entry as an Immich asset, or false for a file that is not
// a picture or a video. A restricted one is a locked one.
func (l *immichLibrary) asset(v *vault.Vault, e *vault.Entry) (immich.Asset, bool) {
	kind := gallery.KindOf(e.Name, e.MIME)
	if kind == gallery.NotMedia {
		return immich.Asset{}, false
	}
	a := immich.Asset{
		ID: e.ID, Name: e.Name, Path: vault.JoinPath(e.Dir, e.Name), Size: e.Size, MIME: e.MIME,
		Video: kind == gallery.Video, Taken: e.ModifiedAt.In(l.zone), Added: e.CreatedAt, Checksum: e.Hash,
	}
	a.Locked, _ = v.Restricted(e.ID)
	a.SHA1 = l.s.immichSums.get(e.Hash)
	if s, ok := l.shapes.get(e.ID, e.Hash); ok {
		a.Width, a.Height, a.Ratio, a.Duration = s.w, s.h, s.ratio, s.length
	}
	return a, true
}

// shaped fills in an asset's proportions from its thumbnail, if it has one
// and they are not already known. A locked asset's is read as the session
// asking may read it.
func (l *immichLibrary) shaped(ctx context.Context, v *vault.Vault, a immich.Asset, hasThumb bool) immich.Asset {
	if a.Ratio > 0 || !hasThumb {
		return a
	}
	data, err := v.Thumb(ctx, a.ID, l.reads(ctx))
	if err != nil {
		return a
	}
	return l.noteRatio(a, data)
}

// noteRatio reads a picture's proportions off a drawing of it and remembers
// them.
func (l *immichLibrary) noteRatio(a immich.Asset, picture []byte) immich.Asset {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(picture))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return a
	}
	a.Ratio = float64(cfg.Width) / float64(cfg.Height)
	l.shapes.put(a.ID, shape{hash: a.Checksum, ratio: a.Ratio})
	return a
}

// noteSize reads a picture's size off the whole file and remembers it.
func (l *immichLibrary) noteSize(e *vault.Entry, whole []byte) {
	if w, h, ok := thumb.SourceSize(whole, e.MIME, e.Name); ok {
		l.shapes.put(e.ID, shape{hash: e.Hash, ratio: float64(w) / float64(h), w: w, h: h})
	}
}

// items is the gallery's pictures for a query: the timeline's, one album's,
// or the locked folder's for a session that has unlocked it.
func (l *immichLibrary) items(ctx context.Context, q immich.Query) (*vault.Vault, []gallery.Item, error) {
	v, lib, home, err := l.library(ctx)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case q.Locked && l.grant(ctx) == nil:
		return nil, nil, immich.ErrNotElevated
	case q.Locked:
		return v, immichItems(v, home, lib.Settings.Folders, true), nil
	case q.Album == "":
		return v, immichItems(v, home, lib.Settings.Folders, false), nil
	}
	album := findAlbum(lib, q.Album)
	if album == nil {
		return nil, nil, immich.ErrNotFound
	}
	return v, album.Resolve(immichResolver(v, home)), nil
}

// findAlbum finds an album by the UUID Immich knows it by.
func findAlbum(lib *gallery.Library, id string) *gallery.Album {
	for _, a := range lib.Albums {
		if albumUUID(a.ID) == id {
			return a
		}
	}
	return nil
}

func (l *immichLibrary) Months(ctx context.Context, q immich.Query) ([]immich.Month, error) {
	_, items, err := l.items(ctx, q)
	if err != nil {
		return nil, err
	}
	months := gallery.NewTimeline(items, l.zone).Months()
	out := make([]immich.Month, len(months))
	for i, m := range months {
		out[i] = immich.Month{Key: m.Key, Count: m.Count}
	}
	return out, nil
}

func (l *immichLibrary) Month(ctx context.Context, key string, q immich.Query) ([]immich.Asset, error) {
	v, items, err := l.items(ctx, q)
	if err != nil {
		return nil, err
	}
	month := gallery.NewTimeline(items, l.zone).Month(key)
	out := make([]immich.Asset, 0, len(month))
	for _, it := range month {
		e, err := v.Entry(it.ID)
		if err != nil {
			continue // erased since the list was read
		}
		if a, ok := l.asset(v, e); ok {
			// A listing never says a restricted file has a thumbnail; the
			// session reading the locked folder may look for itself.
			out = append(out, l.shaped(ctx, v, a, it.Thumb || a.Locked))
		}
	}
	return out, nil
}

// media finds the entry of a picture or a video by ID, for the session
// asking. Everything a client does to a file it names goes through here —
// reading it, drawing it, erasing it, locking it, putting it in an album — so
// a locked file is not found by a session that has not unlocked the folder.
func (l *immichLibrary) media(ctx context.Context, id string) (*vault.Vault, *vault.Entry, immich.Asset, error) {
	v, err := l.open()
	if err != nil {
		return nil, nil, immich.Asset{}, err
	}
	e, err := v.Entry(id)
	if err != nil {
		return nil, nil, immich.Asset{}, immich.ErrNotFound
	}
	a, ok := l.asset(v, e)
	// Restricted is asked again rather than read off the asset: a file that
	// cannot be asked about is not found.
	if restricted, err := v.Restricted(id); !ok || err != nil || restricted && l.grant(ctx) == nil {
		return nil, nil, immich.Asset{}, immich.ErrNotFound
	}
	return v, e, a, nil
}

func (l *immichLibrary) hasThumb(v *vault.Vault, e *vault.Entry) bool {
	for _, id := range v.ThumbIDs(immichScope, e.Dir) {
		if id == e.ID {
			return true
		}
	}
	return false
}

func (l *immichLibrary) Asset(ctx context.Context, id string) (immich.Asset, error) {
	v, e, a, err := l.media(ctx, id)
	if err != nil {
		return immich.Asset{}, err
	}
	return l.shaped(ctx, v, a, l.hasThumb(v, e) || a.Locked), nil
}

// Find looks through the timeline's files by name and by folder. The index
// is all it reads.
func (l *immichLibrary) Find(ctx context.Context, search immich.Search, limit int) ([]immich.Asset, error) {
	v, items, err := l.items(ctx, immich.Query{})
	if err != nil {
		return nil, err
	}
	name, dir := strings.ToLower(search.Name), strings.ToLower(search.Path)
	sort.SliceStable(items, func(i, j int) bool { return items[i].Taken.After(items[j].Taken) })
	out := []immich.Asset{}
	for _, it := range items {
		if len(out) >= limit {
			break
		}
		if !strings.Contains(strings.ToLower(it.Name), name) ||
			!strings.Contains(strings.ToLower(vault.JoinPath(it.Dir, it.Name)), dir) {
			continue
		}
		e, err := v.Entry(it.ID)
		if err != nil {
			continue
		}
		if a, ok := l.asset(v, e); ok {
			out = append(out, l.shaped(ctx, v, a, it.Thumb))
		}
	}
	return out, nil
}

func (l *immichLibrary) Stats(ctx context.Context) (immich.Stats, error) {
	_, items, err := l.items(ctx, immich.Query{})
	if err != nil {
		return immich.Stats{}, err
	}
	var stats immich.Stats
	if v, lib, _, err := l.library(ctx); err == nil {
		stats.Quota = uploadQuota(v, lib)
	}
	for _, it := range items {
		if it.Video {
			stats.Videos++
		} else {
			stats.Images++
		}
		stats.Bytes += it.Size
	}
	return stats, nil
}

// uploadQuota is the quota an Immich upload counts against: the tightest of
// the storage policy quotas standing over the folder uploads are filed
// under. Nil where none does. The vault refuses an upload past it whatever
// is said here; this is so a client can show the limit before it is met.
func uploadQuota(v *vault.Vault, lib *gallery.Library) *immich.Quota {
	standing, err := v.FolderStoragePolicy(lib.Settings.UploadRoot)
	if err != nil || standing == nil || len(standing.Quotas) == 0 {
		return nil
	}
	tightest := standing.Quotas[0]
	for _, q := range standing.Quotas[1:] {
		if q.Limit-q.Used < tightest.Limit-tightest.Used {
			tightest = q
		}
	}
	return &immich.Quota{Limit: tightest.Limit, Used: tightest.Used}
}

// original reads a whole file into memory, for drawing a picture from. It
// is refused for a file the server could not draw anyway.
func (l *immichLibrary) original(ctx context.Context, v *vault.Vault, e *vault.Entry) ([]byte, error) {
	switch thumb.SourceKind(e.MIME, e.Name) {
	case thumb.KindImage, thumb.KindHEIC:
	default:
		return nil, immich.ErrNoPicture
	}
	if e.Size > thumb.MaxSourceBytes {
		l.undrawn(e, fmt.Errorf("it is larger than the %d MB a picture is drawn from", thumb.MaxSourceBytes>>20))
		return nil, immich.ErrNoPicture
	}
	select {
	case l.drawing <- struct{}{}:
		defer func() { <-l.drawing }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	src, _, err := v.OpenSequential(ctx, e.ID, l.reads(ctx))
	if err != nil {
		return nil, immichError(err)
	}
	whole, err := io.ReadAll(io.LimitReader(src, thumb.MaxSourceBytes+1))
	if err != nil {
		return nil, err
	}
	l.noteSize(e, whole)
	if l.s.immichSums.lacking(e.Hash) {
		// The whole file is in hand, which is the one time its SHA-1 costs
		// nothing to learn.
		sum := sha1.Sum(whole)
		l.noteSum(e.Hash, hex.EncodeToString(sum[:]))
	}
	return whole, nil
}

// noteSum writes down a file's SHA-1, to be kept in the vault shortly.
func (l *immichLibrary) noteSum(sha256, sum string) {
	l.s.noteImmichSum(sha256, sum)
}

// frame takes a frame of a video, for drawing its pictures from, and
// remembers the video's size and length. body is the video if it is already
// in hand, and nil to read it from the vault — a few ranges of it, not the
// film.
func (l *immichLibrary) frame(ctx context.Context, v *vault.Vault, e *vault.Entry, body io.ReadSeeker) ([]byte, error) {
	if !thumb.HasVideoTool() {
		l.undrawn(e, thumb.ErrNoVideoTool)
		return nil, immich.ErrNoPicture
	}
	select {
	case l.drawing <- struct{}{}:
		defer func() { <-l.drawing }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if body == nil {
		src, _, err := v.OpenReadSeeker(ctx, e.ID, l.reads(ctx))
		if err != nil {
			return nil, immichError(err)
		}
		body = src
	}
	frame, length, err := thumb.VideoFrame(ctx, body)
	if err != nil {
		l.undrawn(e, err)
		return nil, immich.ErrNoPicture
	}
	if w, h, ok := thumb.SourceSize(frame, frameMIME, frameName); ok {
		l.shapes.put(e.ID, shape{hash: e.Hash, ratio: float64(w) / float64(h), w: w, h: h, length: length})
	}
	return frame, nil
}

// undrawn says in the log, once for a file as it stands, why no picture of
// it could be drawn. Without this the only sign is a grey tile in an app,
// and a 404 that does not say which of several reasons it is.
func (l *immichLibrary) undrawn(e *vault.Entry, err error) {
	if _, said := l.undrawable.LoadOrStore(e.ID+e.Hash, true); !said {
		log.Printf("immich: no picture can be drawn of %s: %v", e.Path(), err)
	}
}

// A video's frame is a JPEG, and is drawn from as one.
const frameMIME, frameName = "image/jpeg", "frame.jpg"

// drawable is the whole of what a file's pictures are drawn from, and the
// kind and name to draw it as: the file itself for a picture, a frame for a
// video.
func (l *immichLibrary) drawable(ctx context.Context, v *vault.Vault, e *vault.Entry) (whole []byte, mime, name string, err error) {
	// A video, or a picture of a kind the server has no decoder of its own
	// for — WebP, AVIF, TIFF, BMP — which ffmpeg reads as a film of one frame.
	if gallery.KindOf(e.Name, e.MIME) == gallery.Video || thumb.SourceKind(e.MIME, e.Name) == "" {
		whole, err = l.frame(ctx, v, e, nil)
		return whole, frameMIME, frameName, err
	}
	whole, err = l.original(ctx, v, e)
	return whole, e.MIME, e.Name, err
}

// Picture is the vault's own thumbnail of a file, or the gallery's larger
// preview. Either is drawn from the file the first time it is asked for, if
// the file is a kind the server can draw, and kept: the thumbnail always, the
// preview where the gallery's settings ask for larger thumbnails.
func (l *immichLibrary) Picture(ctx context.Context, id string, size immich.Size) ([]byte, error) {
	v, e, a, err := l.media(ctx, id)
	if err != nil {
		return nil, err
	}
	if size == immich.Preview {
		if data, err := l.preview(ctx, v, e); err == nil {
			return data, nil
		} else if !errors.Is(err, immich.ErrNoPicture) {
			return nil, err
		}
		// No preview to give: the thumbnail is still a picture of it.
	}
	data, err := v.Thumb(ctx, id, l.reads(ctx))
	if err == nil {
		l.noteRatio(a, data)
		return data, nil
	}
	if !errors.Is(err, vault.ErrNoThumb) {
		return nil, immichError(err)
	}
	whole, mime, name, err := l.drawable(ctx, v, e)
	if err != nil {
		return nil, err
	}
	return l.drawThumb(ctx, v, e, a, whole, mime, name)
}

// drawThumb makes and stores a file's thumbnail from the file.
func (l *immichLibrary) drawThumb(ctx context.Context, v *vault.Vault, e *vault.Entry, a immich.Asset, whole []byte, mime, name string) ([]byte, error) {
	data, err := thumb.FromSource(ctx, whole, mime, name)
	if err != nil {
		l.undrawn(e, err)
		return nil, immich.ErrNoPicture
	}
	if err := v.SetThumb(ctx, e.ID, data); err != nil {
		log.Printf("immich: keeping a thumbnail of %s: %v", e.Path(), err)
	}
	l.noteRatio(a, data)
	return data, nil
}

// preview is the gallery's larger picture of a file: the stored one, or one
// drawn now.
func (l *immichLibrary) preview(ctx context.Context, v *vault.Vault, e *vault.Entry) ([]byte, error) {
	_, lib, home, err := l.library(ctx)
	if err != nil {
		return nil, err
	}
	if stored := previewEntry(v, immichScope, home, e.ID); stored != nil {
		src, _, err := v.OpenSequential(ctx, stored.ID)
		if err != nil {
			return nil, immichError(err)
		}
		return io.ReadAll(io.LimitReader(src, thumb.MaxInputBytes))
	}
	whole, mime, name, err := l.drawable(ctx, v, e)
	if err != nil {
		return nil, err
	}
	return l.drawPreview(ctx, v, e, home, whole, mime, name, lib.Settings.LargeThumbs)
}

// drawPreview makes a file's larger picture, and stores it if keep says to.
// A restricted file's is never kept, as the gallery never keeps one.
func (l *immichLibrary) drawPreview(ctx context.Context, v *vault.Vault, e *vault.Entry, home string, whole []byte, mime, name string, keep bool) ([]byte, error) {
	data, err := thumb.Draw(ctx, whole, mime, name, gallery.PreviewEdge)
	if err != nil {
		return nil, immich.ErrNoPicture
	}
	if restricted, err := v.Restricted(e.ID); keep && err == nil && !restricted {
		dir, name := gallery.PreviewPath(home, e.ID)
		if err := v.Mkdirs(immichScope, []string{dir}); err == nil {
			_, _, err = v.Upload(ctx, immichScope, dir, name, data, vault.UploadOptions{Overwrite: true})
		}
		if err != nil {
			log.Printf("immich: keeping a preview of %s: %v", e.Path(), err)
		}
	}
	return data, nil
}

func (l *immichLibrary) Open(ctx context.Context, id string) (io.ReadSeeker, immich.Asset, error) {
	v, _, a, err := l.media(ctx, id)
	if err != nil {
		return nil, immich.Asset{}, err
	}
	body, _, err := v.OpenReadSeeker(ctx, id, l.reads(ctx))
	if err != nil {
		return nil, immich.Asset{}, immichError(err)
	}
	return body, a, nil
}

// Store files an upload where SAND Gallery would: under the upload root, in
// the folder of the year and month it was taken — unless the timeline
// already holds a file with these very bytes, wherever it is filed and
// whatever it is called there. That is what stops a second device, or the
// Immich app after SAND Gallery's, storing everything twice: the two apps
// do not agree on a picture's date or on the time zone its month is cut in,
// but they send the same bytes.
//
// Either way the upload's SHA-1 is written down, which is what tells an
// Immich app the picture is stored and need not be sent again.
func (l *immichLibrary) Store(ctx context.Context, up immich.Upload) (string, bool, error) {
	name, err := vault.SanitizeName(up.Name)
	if err != nil {
		return "", false, fmt.Errorf("%w: %v", immich.ErrInvalid, err)
	}
	if gallery.KindOf(name, "") == gallery.NotMedia {
		return "", false, fmt.Errorf("%w: %s is not a picture or a video", immich.ErrInvalid, name)
	}
	v, lib, home, setUp, err := l.load(ctx)
	if err != nil {
		return "", false, err
	}
	if !setUp {
		// The first upload is what sets a gallery up, if nothing has yet.
		if v, lib, home, err = l.edit(ctx, func(*vault.Vault, *gallery.Library) error { return nil }); err != nil {
			return "", false, err
		}
		l.s.immichSums.load(ctx, v, home)
	}
	sum256, sum1, err := digests(up.Body)
	if err != nil {
		return "", false, fmt.Errorf("reading the upload: %w", err)
	}
	l.noteSum(sum256, sum1)
	if held := sameBytes(v, home, lib.Settings.Folders, up.Size, sum256); held != "" {
		return held, true, nil
	}
	taken := up.Taken
	if taken.IsZero() {
		taken = time.Now()
	}
	dir := gallery.UploadDir(lib.Settings.UploadRoot, taken, l.zone)
	if err := v.Mkdirs(immichScope, []string{dir}); err != nil {
		return "", false, immichError(err)
	}
	entry, _, err := v.UploadStreamAt(ctx, immichScope, dir, name, up.Body, up.Size, vault.UploadOptions{ModifiedAt: taken})
	if err != nil {
		return "", false, immichError(err)
	}
	l.drawUpload(ctx, v, entry, home, up.Body, lib.Settings.LargeThumbs)
	return entry.ID, false, nil
}

// digests reads an upload through once and answers with its SHA-256 and its
// SHA-1, in hex, leaving it at its start to be read again and stored.
func digests(body io.ReadSeeker) (sum256, sum1 string, err error) {
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	h256, h1 := sha256.New(), sha1.New()
	if _, err := io.Copy(io.MultiWriter(h256, h1), body); err != nil {
		return "", "", err
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(h256.Sum(nil)), hex.EncodeToString(h1.Sum(nil)), nil
}

// sameBytes finds a picture already on the timeline that is, byte for byte,
// a file of this size and SHA-256, and answers with its ID, or "". The vault
// keeps a SHA-256 of every file, so no stored file is read. A restricted file
// counts: see immichShows.
func sameBytes(v *vault.Vault, home string, folders []string, size int64, sum256 string) string {
	for _, it := range galleryItems(v, immichScope, home, folders) {
		if it.Size != size {
			continue
		}
		if e, err := v.Entry(it.ID); err == nil && strings.EqualFold(e.Hash, sum256) {
			return e.ID
		}
	}
	return ""
}

// Known finds the assets that have the SHA-1s asked about, restricted ones
// among them: see immichShows.
func (l *immichLibrary) Known(ctx context.Context, sha1s []string) (map[string]string, error) {
	v, lib, home, err := l.library(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	wanted := l.s.immichSums.reverse(sha1s)
	if len(wanted) == 0 {
		return out, nil
	}
	for _, it := range galleryItems(v, immichScope, home, lib.Settings.Folders) {
		e, err := v.Entry(it.ID)
		if err != nil {
			continue
		}
		if sum, ok := wanted[strings.ToLower(e.Hash)]; ok {
			out[sum] = e.ID
		}
	}
	return out, nil
}

// Snapshot is the timeline, the locked folder and the albums as they stand.
// It reads the index alone: shapes are what has already been learned, and
// nothing is measured. Locked pictures are in it for any session, by name and
// date and marked as locked — what SAND Vault's own listing says of a
// restricted file — because Immich's app draws its locked folder from the
// copy it keeps.
func (l *immichLibrary) Snapshot(ctx context.Context) (immich.Snapshot, error) {
	v, lib, home, err := l.library(ctx)
	if err != nil {
		return immich.Snapshot{}, err
	}
	items := galleryItems(v, immichScope, home, lib.Settings.Folders)
	snap := immich.Snapshot{Assets: make([]immich.Asset, 0, len(items)), Albums: []immich.AlbumItems{}, Quota: uploadQuota(v, lib)}
	for _, it := range items {
		e, err := v.Entry(it.ID)
		if err != nil {
			continue
		}
		if a, ok := l.asset(v, e); ok {
			snap.Assets = append(snap.Assets, a)
		}
	}
	sort.SliceStable(snap.Assets, func(i, j int) bool {
		a, b := snap.Assets[i], snap.Assets[j]
		if !a.Taken.Equal(b.Taken) {
			return a.Taken.After(b.Taken)
		}
		return a.ID < b.ID
	})
	find := immichResolver(v, home)
	for _, a := range lib.Albums {
		resolved := a.Resolve(find)
		held := immich.AlbumItems{Album: albumOf(a, resolved), Items: make([]string, 0, len(resolved))}
		for _, it := range resolved {
			held.Items = append(held.Items, it.ID)
		}
		snap.Albums = append(snap.Albums, held)
	}
	// A checksum is learned by reading the file, which nobody has asked to
	// do for a restricted one.
	l.s.backfillImmichSums(l, v, immichItems(v, home, lib.Settings.Folders, false))
	return snap, nil
}

// drawUpload makes the pictures of a file that has just arrived, from the
// copy of it still in hand. An Immich client sends no thumbnail of its own,
// as SAND's do, so this is where one comes from. A picture that will not
// draw is not an upload that failed: the file is stored.
func (l *immichLibrary) drawUpload(ctx context.Context, v *vault.Vault, e *vault.Entry, home string, body io.ReadSeeker, preview bool) {
	var whole []byte
	mime, name := e.MIME, e.Name
	switch {
	case gallery.KindOf(e.Name, e.MIME) == gallery.Video:
		frame, err := l.frame(ctx, v, e, body)
		if err != nil {
			return
		}
		whole, mime, name = frame, frameMIME, frameName
	case e.Size > thumb.MaxSourceBytes:
		return
	default:
		if kind := thumb.SourceKind(e.MIME, e.Name); kind != thumb.KindImage && kind != thumb.KindHEIC {
			return
		}
		if _, err := body.Seek(0, io.SeekStart); err != nil {
			return
		}
		read, err := io.ReadAll(io.LimitReader(body, thumb.MaxSourceBytes+1))
		if err != nil {
			return
		}
		whole = read
		l.noteSize(e, whole)
	}
	a, _ := l.asset(v, e)
	if _, err := l.drawThumb(ctx, v, e, a, whole, mime, name); err != nil {
		return
	}
	if preview {
		_, _ = l.drawPreview(ctx, v, e, home, whole, mime, name, true)
	}
}

// Delete erases pictures as SAND Gallery does: one detached run, which SAND
// Vault's own pages show and can stop, with the gallery's previews of the
// pictures following them out.
func (l *immichLibrary) Delete(ctx context.Context, ids []string) error {
	v, err := l.s.Vault()
	if err != nil {
		return err
	}
	targets := make([]relocateTarget, 0, len(ids))
	for _, id := range ids {
		// Only what a client could have been shown: an ID is not a way to
		// erase a file that is not a picture.
		if _, _, _, err := l.media(ctx, id); err == nil {
			targets = append(targets, relocateTarget{ID: id})
		}
	}
	if len(targets) == 0 {
		return nil
	}
	plan, err := planErase(v, targets)
	if err != nil {
		return immichError(err)
	}
	if len(plan.ids) == 0 {
		return nil
	}
	sweepPreviewsAfter(v, immichScope, plan)
	_, err = l.s.launchErase(v, eraseLabel(v, targets), plan)
	return err
}

// albumOf is a gallery album as Immich is told of it.
func albumOf(a *gallery.Album, items []gallery.Item) immich.Album {
	view := viewOfAlbum(a, items)
	out := immich.Album{
		ID: albumUUID(a.ID), Name: a.Name, Cover: view.Cover,
		Created: a.Created, Updated: a.Updated, Count: len(items),
	}
	for _, it := range items {
		if out.Oldest.IsZero() || it.Taken.Before(out.Oldest) {
			out.Oldest = it.Taken
		}
		if it.Taken.After(out.Newest) {
			out.Newest = it.Taken
		}
	}
	return out
}

func (l *immichLibrary) Albums(ctx context.Context, asset string) ([]immich.Album, error) {
	v, lib, home, err := l.library(ctx)
	if err != nil {
		return nil, err
	}
	only := map[string]bool{}
	if asset != "" && immichShows(v, asset) {
		for _, id := range lib.AlbumsOf(asset) {
			only[id] = true
		}
	}
	find := immichResolver(v, home)
	out := []immich.Album{}
	for _, a := range lib.Albums {
		if asset != "" && !only[a.ID] {
			continue
		}
		out = append(out, albumOf(a, a.Resolve(find)))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out, nil
}

func (l *immichLibrary) Album(ctx context.Context, id string) (immich.Album, error) {
	v, lib, home, err := l.library(ctx)
	if err != nil {
		return immich.Album{}, err
	}
	a := findAlbum(lib, id)
	if a == nil {
		return immich.Album{}, immich.ErrNotFound
	}
	return albumOf(a, a.Resolve(immichResolver(v, home))), nil
}

// immichUntitled is the name given to an album made with none. Immich's page
// makes the album first and asks for its name afterwards; a gallery album has
// to have one, and one nobody else has.
const immichUntitled = "Untitled"

// freeAlbumName is name, or name with the first number after it that makes
// it one no album has.
func freeAlbumName(lib *gallery.Library, name string) string {
	taken := map[string]bool{}
	for _, a := range lib.Albums {
		taken[strings.ToLower(a.Name)] = true
	}
	candidate := name
	for n := 2; taken[strings.ToLower(candidate)]; n++ {
		candidate = fmt.Sprintf("%s (%d)", name, n)
	}
	return candidate
}

// editAlbum changes one album and answers with it as it now is.
func (l *immichLibrary) editAlbum(ctx context.Context, id string, change func(v *vault.Vault, lib *gallery.Library, galleryID string) error) (immich.Album, error) {
	var galleryID string
	v, lib, home, err := l.edit(ctx, func(v *vault.Vault, lib *gallery.Library) error {
		a := findAlbum(lib, id)
		if a == nil {
			return gallery.ErrNoAlbum
		}
		galleryID = a.ID
		return change(v, lib, galleryID)
	})
	if err != nil {
		return immich.Album{}, err
	}
	a, err := lib.Album(galleryID)
	if err != nil {
		return immich.Album{}, immichError(err)
	}
	return albumOf(a, a.Resolve(immichResolver(v, home))), nil
}

func (l *immichLibrary) CreateAlbum(ctx context.Context, name string, assets []string) (immich.Album, error) {
	var galleryID string
	v, lib, home, err := l.edit(ctx, func(v *vault.Vault, lib *gallery.Library) error {
		id, err := newAlbumID()
		if err != nil {
			return err
		}
		for _, asset := range assets {
			if _, err := v.Entry(asset); err == nil && !immichShows(v, asset) {
				return fmt.Errorf("no such file: %s", asset)
			}
		}
		refs, err := refsFor(v, assets)
		if err != nil {
			return err
		}
		if strings.TrimSpace(name) == "" {
			name = freeAlbumName(lib, immichUntitled)
		}
		now := time.Now()
		if _, err := lib.CreateAlbum(id, name, now); err != nil {
			return err
		}
		galleryID = id
		_, err = lib.Add(id, refs, now)
		return err
	})
	if err != nil {
		return immich.Album{}, err
	}
	a, err := lib.Album(galleryID)
	if err != nil {
		return immich.Album{}, immichError(err)
	}
	return albumOf(a, a.Resolve(immichResolver(v, home))), nil
}

func (l *immichLibrary) UpdateAlbum(ctx context.Context, id string, change immich.AlbumChange) (immich.Album, error) {
	return l.editAlbum(ctx, id, func(v *vault.Vault, lib *gallery.Library, galleryID string) error {
		now := time.Now()
		if change.Name != nil {
			if err := lib.RenameAlbum(galleryID, *change.Name, now); err != nil {
				return err
			}
		}
		if change.Cover != nil {
			return lib.SetCover(galleryID, *change.Cover, now)
		}
		return nil
	})
}

func (l *immichLibrary) DeleteAlbum(ctx context.Context, id string) error {
	_, _, _, err := l.edit(ctx, func(v *vault.Vault, lib *gallery.Library) error {
		a := findAlbum(lib, id)
		if a == nil {
			return gallery.ErrNoAlbum
		}
		return lib.DeleteAlbum(a.ID)
	})
	return err
}

// held is the IDs of the files an album lists.
func held(a *gallery.Album) map[string]bool {
	out := make(map[string]bool, len(a.Items))
	for _, ref := range a.Items {
		out[ref.ID] = true
	}
	return out
}

func (l *immichLibrary) AddToAlbum(ctx context.Context, id string, assets []string) ([]string, error) {
	added := []string{}
	_, err := l.editAlbum(ctx, id, func(v *vault.Vault, lib *gallery.Library, galleryID string) error {
		a, err := lib.Album(galleryID)
		if err != nil {
			return err
		}
		in := held(a)
		var fresh []string
		for _, asset := range assets {
			// One that is already in, names no picture, or is in the locked
			// folder is left out rather than failing the rest.
			if _, _, a, err := l.media(ctx, asset); err == nil && !a.Locked && !in[asset] {
				fresh = append(fresh, asset)
				in[asset] = true
			}
		}
		refs, err := refsFor(v, fresh)
		if err != nil {
			return err
		}
		added = fresh
		_, err = lib.Add(galleryID, refs, time.Now())
		return err
	})
	if err != nil {
		return nil, err
	}
	return added, nil
}

func (l *immichLibrary) RemoveFromAlbum(ctx context.Context, id string, assets []string) ([]string, error) {
	removed := []string{}
	_, err := l.editAlbum(ctx, id, func(v *vault.Vault, lib *gallery.Library, galleryID string) error {
		a, err := lib.Album(galleryID)
		if err != nil {
			return err
		}
		in := held(a)
		for _, asset := range assets {
			if in[asset] && immichShows(v, asset) {
				removed = append(removed, asset)
			}
		}
		_, err = lib.Remove(galleryID, removed, time.Now())
		return err
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

// immichUnanswered keeps a note of the parts of Immich's API that were asked
// for and are not here, each once: it is how a new version of a client shows
// what it has started to need, without a line in the log for every picture.
type immichUnanswered struct {
	mu   sync.Mutex
	seen map[string]bool
}

var immichIDs = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

func (u *immichUnanswered) logf(format string, args ...any) {
	line := immichIDs.ReplaceAllString(fmt.Sprintf(format, args...), "{id}")
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.seen == nil {
		u.seen = map[string]bool{}
	}
	if u.seen[line] || len(u.seen) >= 500 {
		return
	}
	u.seen[line] = true
	log.Print(line)
}

// ImmichHandler serves the vault to Immich's clients: its API, and its web
// page when ImmichWeb names a copy of one. It shares the vault, the sessions
// and the gallery's Library with Handler, which has to have been built first.
func (s *Server) ImmichHandler() (http.Handler, error) {
	if s.sessions == nil {
		if _, err := s.Handler(); err != nil {
			return nil, err
		}
	}
	s.immichServed.Store(true)
	opts := immich.Options{
		Library:   newImmichLibrary(s),
		Sessions:  immichSessions{s},
		Build:     "SAND Vault " + version.String(),
		OwnerName: "SAND Vault " + version.String(),
		MaxUpload: s.MaxUploadSize,
		Secure:    isSecureRequest,
		Logf:      (&immichUnanswered{}).logf,
	}
	opts.Images, opts.Videos = gallery.Extensions()
	if s.ImmichWeb != "" {
		if _, err := os.Stat(filepath.Join(s.ImmichWeb, "index.html")); err != nil {
			return nil, fmt.Errorf("%s does not hold Immich's web client (there is no index.html in it): %w", s.ImmichWeb, err)
		}
		opts.Web = os.DirFS(s.ImmichWeb)
	}
	handler := immich.NewHandler(opts)
	s.immichHandler.Store(handler)
	return handler, nil
}

// tellImmich has the signed-in Immich apps ask for the library again after
// a change that did not come through Immich's API: an album made, renamed,
// filled or deleted in SAND Gallery. It does nothing when Immich is not
// served, or the change was to a sub vault, which Immich is not shown.
func (s *Server) tellImmich(scope vault.Scope) {
	if h := s.immichHandler.Load(); h != nil && scope == immichScope {
		h.Changed()
	}
}
