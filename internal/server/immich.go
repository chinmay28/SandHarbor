package server

import (
	"bytes"
	"context"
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

// immichDefaultHome is where a gallery is set up when the first thing to ask
// for one is an Immich client, which has no way to be asked where the photos
// are: the folder SAND Gallery itself suggests.
const immichDefaultHome = "/Photos"

// immichScope is the vault an Immich client sees: the main one. A sub vault
// has its own password and would be its own sign-in.
const immichScope = vault.Scope("")

// immichAlbumSpace is the namespace album IDs are hashed under to make the
// UUIDs Immich requires of them. Any fixed value will do; it must not change.
var immichAlbumSpace = uuid.MustParse("5a4e4400-0000-4000-8000-00000000a1b0")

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
	return a.s.sessions.issue()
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

// Logout ends this session and no other. The vault stays open for whoever
// else is signed in, and locks itself when nobody is.
func (a immichSessions) Logout(token string) { a.s.sessions.revoke(token) }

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
	if old, ok := c.known[id]; ok && old.hash == s.hash && old.w > 0 && s.w == 0 {
		return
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
		return v, gallery.NewLibrary(immichDefaultHome), immichDefaultHome, false, nil
	}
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
			lib := gallery.NewLibrary(immichDefaultHome)
			return lib, immichDefaultHome, v.Mkdirs(immichScope, []string{lib.Settings.UploadRoot})
		},
		func(lib *gallery.Library) error { return change(v, lib) })
	return v, lib, home, immichError(err)
}

// asset is a vault entry as an Immich asset, or false for a file that is not
// a picture or a video.
func (l *immichLibrary) asset(e *vault.Entry) (immich.Asset, bool) {
	kind := gallery.KindOf(e.Name, e.MIME)
	if kind == gallery.NotMedia {
		return immich.Asset{}, false
	}
	a := immich.Asset{
		ID: e.ID, Name: e.Name, Path: vault.JoinPath(e.Dir, e.Name), Size: e.Size, MIME: e.MIME,
		Video: kind == gallery.Video, Taken: e.ModifiedAt.In(l.zone), Added: e.CreatedAt, Checksum: e.Hash,
	}
	if s, ok := l.shapes.get(e.ID, e.Hash); ok {
		a.Width, a.Height, a.Ratio = s.w, s.h, s.ratio
	}
	return a, true
}

// shaped fills in an asset's proportions from its thumbnail, if it has one
// and they are not already known.
func (l *immichLibrary) shaped(ctx context.Context, v *vault.Vault, a immich.Asset, hasThumb bool) immich.Asset {
	if a.Ratio > 0 || !hasThumb {
		return a
	}
	data, err := v.Thumb(ctx, a.ID)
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

// items is the gallery's pictures for a query: the timeline's, or one
// album's.
func (l *immichLibrary) items(ctx context.Context, q immich.Query) (*vault.Vault, []gallery.Item, error) {
	v, lib, home, err := l.library(ctx)
	if err != nil {
		return nil, nil, err
	}
	if q.Album == "" {
		return v, galleryItems(v, immichScope, home, lib.Settings.Folders), nil
	}
	album := findAlbum(lib, q.Album)
	if album == nil {
		return nil, nil, immich.ErrNotFound
	}
	return v, album.Resolve(resolver(v, immichScope, home)), nil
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
		if a, ok := l.asset(e); ok {
			out = append(out, l.shaped(ctx, v, a, it.Thumb))
		}
	}
	return out, nil
}

// media finds the entry of a picture or a video by ID.
func (l *immichLibrary) media(id string) (*vault.Vault, *vault.Entry, immich.Asset, error) {
	v, err := l.s.Vault()
	if err != nil {
		return nil, nil, immich.Asset{}, err
	}
	if !v.Unlocked() {
		return nil, nil, immich.Asset{}, immich.ErrLocked
	}
	e, err := v.Entry(id)
	if err != nil {
		return nil, nil, immich.Asset{}, immich.ErrNotFound
	}
	a, ok := l.asset(e)
	if !ok {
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
	v, e, a, err := l.media(id)
	if err != nil {
		return immich.Asset{}, err
	}
	return l.shaped(ctx, v, a, l.hasThumb(v, e)), nil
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
		if a, ok := l.asset(e); ok {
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

// original reads a whole file into memory, for drawing a picture from. It
// is refused for a file the server could not draw anyway.
func (l *immichLibrary) original(ctx context.Context, v *vault.Vault, e *vault.Entry) ([]byte, error) {
	switch thumb.SourceKind(e.MIME, e.Name) {
	case thumb.KindImage, thumb.KindHEIC:
	default:
		return nil, immich.ErrNoPicture
	}
	if e.Size > thumb.MaxSourceBytes {
		return nil, immich.ErrNoPicture
	}
	select {
	case l.drawing <- struct{}{}:
		defer func() { <-l.drawing }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	src, _, err := v.OpenSequential(ctx, e.ID)
	if err != nil {
		return nil, immichError(err)
	}
	whole, err := io.ReadAll(io.LimitReader(src, thumb.MaxSourceBytes+1))
	if err != nil {
		return nil, err
	}
	l.noteSize(e, whole)
	return whole, nil
}

// Picture is the vault's own thumbnail of a file, or the gallery's larger
// preview. Either is drawn from the file the first time it is asked for, if
// the file is a kind the server can draw, and kept: the thumbnail always, the
// preview where the gallery's settings ask for larger thumbnails.
func (l *immichLibrary) Picture(ctx context.Context, id string, size immich.Size) ([]byte, error) {
	v, e, a, err := l.media(id)
	if err != nil {
		return nil, err
	}
	// A picture of a file is as shut as the file.
	if err := v.CheckReadable(id); err != nil {
		return nil, immich.ErrNoPicture
	}
	if size == immich.Preview {
		if data, err := l.preview(ctx, v, e); err == nil {
			return data, nil
		} else if !errors.Is(err, immich.ErrNoPicture) {
			return nil, err
		}
		// No preview to give: the thumbnail is still a picture of it.
	}
	data, err := v.Thumb(ctx, id)
	if err == nil {
		l.noteRatio(a, data)
		return data, nil
	}
	if !errors.Is(err, vault.ErrNoThumb) {
		return nil, immichError(err)
	}
	whole, err := l.original(ctx, v, e)
	if err != nil {
		return nil, err
	}
	return l.drawThumb(ctx, v, e, a, whole)
}

// drawThumb makes and stores a file's thumbnail from the file.
func (l *immichLibrary) drawThumb(ctx context.Context, v *vault.Vault, e *vault.Entry, a immich.Asset, whole []byte) ([]byte, error) {
	data, err := thumb.FromSource(ctx, whole, e.MIME, e.Name)
	if err != nil {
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
	whole, err := l.original(ctx, v, e)
	if err != nil {
		return nil, err
	}
	return l.drawPreview(ctx, v, e, home, whole, lib.Settings.LargeThumbs)
}

// drawPreview makes a file's larger picture, and stores it if keep says to.
// A restricted file's is never kept, as the gallery never keeps one.
func (l *immichLibrary) drawPreview(ctx context.Context, v *vault.Vault, e *vault.Entry, home string, whole []byte, keep bool) ([]byte, error) {
	data, err := thumb.Draw(ctx, whole, e.MIME, e.Name, gallery.PreviewEdge)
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
	v, _, a, err := l.media(id)
	if err != nil {
		return nil, immich.Asset{}, err
	}
	body, _, err := v.OpenReadSeeker(ctx, id)
	if err != nil {
		return nil, immich.Asset{}, immichError(err)
	}
	return body, a, nil
}

// Store files an upload where SAND Gallery would: under the upload root, in
// the folder of the year and month it was taken. A file of that name and
// size already there is the same picture sent again — which is the gallery's
// rule for a phone's backup, and what stops a second device, or the Immich
// app after SAND Gallery, storing everything twice.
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
	}
	taken := up.Taken
	if taken.IsZero() {
		taken = time.Now()
	}
	dir := gallery.UploadDir(lib.Settings.UploadRoot, taken, l.zone)
	if held, err := v.EntryByPath(immichScope, vault.JoinPath(dir, name)); err == nil && held != nil && held.Size == up.Size {
		return held.ID, true, nil
	}
	held, err := l.sameBytes(v, home, lib.Settings.Folders, up)
	if err != nil {
		return "", false, err
	}
	if held != "" {
		return held, true, nil
	}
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

// sameBytes finds a picture already on the timeline that is, byte for byte,
// the upload — the same picture filed somewhere else, by another name or
// under another date — and answers with its ID, or "". The vault keeps a
// SHA-256 of every file, so the upload is hashed only if some picture is
// exactly its size, and no stored file is read at all.
func (l *immichLibrary) sameBytes(v *vault.Vault, home string, folders []string, up immich.Upload) (string, error) {
	var candidates []*vault.Entry
	for _, it := range galleryItems(v, immichScope, home, folders) {
		if it.Size != up.Size {
			continue
		}
		if e, err := v.Entry(it.ID); err == nil && e.Hash != "" {
			candidates = append(candidates, e)
		}
	}
	if len(candidates) == 0 {
		return "", nil
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, up.Body); err != nil {
		return "", fmt.Errorf("reading the upload: %w", err)
	}
	// Back to the start: the upload is read again to be stored.
	if _, err := up.Body.Seek(0, io.SeekStart); err != nil {
		return "", fmt.Errorf("reading the upload: %w", err)
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	for _, e := range candidates {
		if strings.EqualFold(e.Hash, digest) {
			return e.ID, nil
		}
	}
	return "", nil
}

// drawUpload makes the pictures of a file that has just arrived, from the
// copy of it still in hand. An Immich client sends no thumbnail of its own,
// as SAND's do, so this is where one comes from. A picture that will not
// draw is not an upload that failed: the file is stored.
func (l *immichLibrary) drawUpload(ctx context.Context, v *vault.Vault, e *vault.Entry, home string, body io.ReadSeeker, preview bool) {
	if kind := thumb.SourceKind(e.MIME, e.Name); kind != thumb.KindImage && kind != thumb.KindHEIC {
		return
	}
	if e.Size > thumb.MaxSourceBytes {
		return
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return
	}
	whole, err := io.ReadAll(io.LimitReader(body, thumb.MaxSourceBytes+1))
	if err != nil {
		return
	}
	l.noteSize(e, whole)
	a, _ := l.asset(e)
	if _, err := l.drawThumb(ctx, v, e, a, whole); err != nil {
		return
	}
	if preview {
		_, _ = l.drawPreview(ctx, v, e, home, whole, true)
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
		if _, _, _, err := l.media(id); err == nil {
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
	l.s.sweepPreviewsAfter(ctx, v, immichScope, plan)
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
	for _, id := range lib.AlbumsOf(asset) {
		only[id] = true
	}
	find := resolver(v, immichScope, home)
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
	return albumOf(a, a.Resolve(resolver(v, immichScope, home))), nil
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
	return albumOf(a, a.Resolve(resolver(v, immichScope, home))), nil
}

func (l *immichLibrary) CreateAlbum(ctx context.Context, name string, assets []string) (immich.Album, error) {
	var galleryID string
	v, lib, home, err := l.edit(ctx, func(v *vault.Vault, lib *gallery.Library) error {
		id, err := newAlbumID()
		if err != nil {
			return err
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
	return albumOf(a, a.Resolve(resolver(v, immichScope, home))), nil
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
			// One that is already in, or names no picture, is left out
			// rather than failing the rest.
			if _, _, _, err := l.media(asset); err == nil && !in[asset] {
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
			if in[asset] {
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
	opts := immich.Options{
		Library:   newImmichLibrary(s),
		Sessions:  immichSessions{s},
		Build:     "SAND Vault " + version.String(),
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
	return immich.NewHandler(opts), nil
}
