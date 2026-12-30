package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chinmay28/SandHarbor/internal/gallery"
	"github.com/chinmay28/SandHarbor/internal/thumb"
	"github.com/chinmay28/SandHarbor/internal/vault"
)

// SAND Gallery's API: the vault read as a photo library.
//
// Nothing here stores a picture differently. The timeline is the index read
// by date; a thumbnail is the vault's own, from GET /api/files/{id}/thumb; an
// upload is an ordinary upload, filed under a year and a month. The one thing
// the gallery keeps is its Library — settings and albums — as a small file in
// the vault, at <home>/.sand-gallery/gallery.json, so every device that opens
// the vault finds the same albums without being told where to look.
// internal/gallery holds the rules; this file reads and writes the vault.

// galleryState is the server's hold on the Library: one writer at a time, and
// the last document read, so a timeline does not fetch it from the clouds on
// every scroll.
type galleryState struct {
	mu     sync.Mutex
	cached map[vault.Scope]*galleryCached
}

type galleryCached struct {
	entryID string
	hash    string
	lib     *gallery.Library
}

// galleryZone reads the viewer's time zone from the request: tz is minutes
// east of UTC, which is what a browser can say. Absent or absurd is UTC.
func galleryZone(raw string) *time.Location {
	minutes, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || minutes < -14*60 || minutes > 14*60 {
		return time.UTC
	}
	return time.FixedZone("viewer", minutes*60)
}

// findLibrary looks through the index for the gallery's Library. With more
// than one — two galleries set up on two folders — the one nearest the root
// wins, then the first by path, so every device picks the same.
func findLibrary(v *vault.Vault, scope vault.Scope) (*vault.Entry, string, error) {
	entries, err := v.Descendants(scope, "/")
	if err != nil {
		return nil, "", err
	}
	var best *vault.Entry
	var bestHome string
	for _, e := range entries {
		if e.Name != gallery.LibraryFile {
			continue
		}
		home, ok := gallery.HomeOf(vault.JoinPath(e.Dir, e.Name))
		if !ok {
			continue
		}
		if best == nil || strings.Count(home, "/") < strings.Count(bestHome, "/") ||
			(strings.Count(home, "/") == strings.Count(bestHome, "/") && home < bestHome) {
			best, bestHome = e, home
		}
	}
	return best, bestHome, nil
}

// loadLibrary returns the stored Library and its home folder, or nil when the
// gallery has not been set up in this vault. The caller holds s.gallery.mu.
func (s *Server) loadLibrary(ctx context.Context, v *vault.Vault, scope vault.Scope) (*gallery.Library, string, error) {
	entry, home, err := findLibrary(v, scope)
	if err != nil || entry == nil {
		return nil, "", err
	}
	if c := s.gallery.cached[scope]; c != nil && c.entryID == entry.ID && c.hash == entry.Hash {
		return c.lib, home, nil
	}
	src, _, err := v.OpenSequential(ctx, entry.ID)
	if err != nil {
		return nil, "", err
	}
	data, err := io.ReadAll(io.LimitReader(src, 64<<20))
	if err != nil {
		return nil, "", err
	}
	lib, err := gallery.ParseLibrary(data)
	if err != nil {
		return nil, "", err
	}
	s.rememberLibrary(scope, entry, lib)
	return lib, home, nil
}

func (s *Server) rememberLibrary(scope vault.Scope, entry *vault.Entry, lib *gallery.Library) {
	if s.gallery.cached == nil {
		s.gallery.cached = map[vault.Scope]*galleryCached{}
	}
	s.gallery.cached[scope] = &galleryCached{entryID: entry.ID, hash: entry.Hash, lib: lib}
}

// saveLibrary writes the Library into the vault under home, making its folder
// if this is the first time.
func (s *Server) saveLibrary(ctx context.Context, v *vault.Vault, scope vault.Scope, home string, lib *gallery.Library) error {
	data, err := lib.Encode()
	if err != nil {
		return err
	}
	dir := vault.JoinPath(vault.CleanDir(home), gallery.MetaDir)
	if err := v.Mkdirs(scope, []string{dir}); err != nil {
		return err
	}
	entry, _, err := v.Upload(ctx, scope, dir, gallery.LibraryFile, data, vault.UploadOptions{Overwrite: true})
	if err != nil {
		return err
	}
	s.rememberLibrary(scope, entry, lib)
	return nil
}

// galleryItems reads the pictures and videos under folders out of the index.
// A folder that is gone is skipped: a setting naming it should not empty the
// whole timeline.
func galleryItems(v *vault.Vault, scope vault.Scope, home string, folders []string) []gallery.Item {
	previews := previewIDs(v, scope, home)
	seen := map[string]bool{}
	thumbs := map[string]map[string]bool{}
	var out []gallery.Item
	for _, folder := range folders {
		entries, err := v.Descendants(scope, folder)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if seen[e.ID] {
				continue
			}
			seen[e.ID] = true
			kind := gallery.KindOf(e.Name, e.MIME)
			if kind == gallery.NotMedia {
				continue
			}
			held, ok := thumbs[e.Dir]
			if !ok {
				held = map[string]bool{}
				for _, id := range v.ThumbIDs(scope, e.Dir) {
					held[id] = true
				}
				thumbs[e.Dir] = held
			}
			item := galleryItem(e, kind, held[e.ID])
			item.Preview = previews[e.ID]
			out = append(out, item)
		}
	}
	return out
}

// previewIDs is the files the gallery holds a larger preview of.
func previewIDs(v *vault.Vault, scope vault.Scope, home string) map[string]bool {
	out := map[string]bool{}
	entries, err := v.Descendants(scope, gallery.PreviewsDir(home))
	if err != nil {
		return out // no previews folder: none kept
	}
	for _, e := range entries {
		if id, ok := gallery.PreviewOf(e.Name); ok {
			out[id] = true
		}
	}
	return out
}

func galleryItem(e *vault.Entry, kind gallery.Kind, thumb bool) gallery.Item {
	return gallery.Item{
		ID: e.ID, Dir: e.Dir, Name: e.Name, Size: e.Size,
		Taken: e.ModifiedAt.UTC(), Video: kind == gallery.Video, Thumb: thumb,
	}
}

// galleryView is what GET /api/gallery answers with.
type galleryView struct {
	Configured bool `json:"configured"`
	// Root is the folder new pictures are filed under by year and month,
	// from SAND Gallery and from an Immich app alike. Before anything has
	// set the gallery up it is where an Immich app's first upload would put
	// it, so the answer to "where will my photos go" is never "nowhere yet".
	Root     string            `json:"root"`
	Home     string            `json:"home,omitempty"`
	Settings *gallery.Settings `json:"settings,omitempty"`
	Albums   []albumView       `json:"albums"`
}

// albumView is an album without its list of pictures, which a grid of albums
// does not need: how many there are and which one to draw.
type albumView struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	Count   int       `json:"count"`
	Cover   string    `json:"cover,omitempty"`
}

func viewOfAlbum(a *gallery.Album, items []gallery.Item) albumView {
	view := albumView{ID: a.ID, Name: a.Name, Created: a.Created, Updated: a.Updated, Count: len(items)}
	held := map[string]bool{}
	var newest gallery.Item
	for _, it := range items {
		held[it.ID] = true
		if newest.ID == "" || it.Taken.After(newest.Taken) {
			newest = it
		}
	}
	switch {
	case a.Cover != "" && held[a.Cover]:
		view.Cover = a.Cover
	default:
		view.Cover = newest.ID
	}
	return view
}

// resolver finds the file a reference points at: by ID, and failing that by
// the path it had, which is what survives an index rebuilt with new IDs.
func resolver(v *vault.Vault, scope vault.Scope, home string) func(gallery.Ref) (gallery.Item, bool) {
	previews := previewIDs(v, scope, home)
	return func(r gallery.Ref) (gallery.Item, bool) {
		e, err := v.Entry(r.ID)
		if err != nil && r.Path != "" {
			e, err = v.EntryByPath(scope, r.Path)
		}
		if err != nil || e == nil {
			return gallery.Item{}, false
		}
		kind := gallery.KindOf(e.Name, e.MIME)
		if kind == gallery.NotMedia {
			return gallery.Item{}, false
		}
		thumb := false
		for _, id := range v.ThumbIDs(scope, e.Dir) {
			if id == e.ID {
				thumb = true
				break
			}
		}
		item := galleryItem(e, kind, thumb)
		item.Preview = previews[e.ID]
		return item, true
	}
}

func (s *Server) viewOfLibrary(v *vault.Vault, scope vault.Scope, lib *gallery.Library, home string) galleryView {
	if lib == nil {
		return galleryView{Root: defaultGalleryHome, Albums: []albumView{}}
	}
	settings := lib.Settings
	view := galleryView{Configured: true, Root: settings.UploadRoot, Home: home, Settings: &settings, Albums: []albumView{}}
	find := resolver(v, scope, home)
	for _, a := range lib.Albums {
		view.Albums = append(view.Albums, viewOfAlbum(a, a.Resolve(find)))
	}
	sort.SliceStable(view.Albums, func(i, j int) bool { return view.Albums[i].Updated.After(view.Albums[j].Updated) })
	return view
}

// handleGallery answers what the gallery knows: whether it has been set up in
// this vault, its settings, and its albums.
func (s *Server) handleGallery(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := contextWithTimeout(r, 2*time.Minute)
	defer cancel()
	v, _ := s.Vault()
	scope := requestScope(r)

	s.gallery.mu.Lock()
	defer s.gallery.mu.Unlock()
	lib, home, err := s.loadLibrary(ctx, v, scope)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.viewOfLibrary(v, scope, lib, home))
}

// errNotSetUp is a change asked of a gallery that has not been set up in
// this vault.
var errNotSetUp = errors.New("the gallery has not been set up in this vault")

// editLibrary is every write to the Library: read it, change it, store it,
// and answer with what it now holds and where it is kept. A gallery that has
// not been set up is errNotSetUp unless setup makes one. The errors a change
// returns come back as they are.
func (s *Server) editLibrary(ctx context.Context, v *vault.Vault, scope vault.Scope,
	setup func() (*gallery.Library, string, error), change func(*gallery.Library) error) (*gallery.Library, string, error) {
	s.gallery.mu.Lock()
	defer s.gallery.mu.Unlock()
	lib, home, err := s.loadLibrary(ctx, v, scope)
	if err != nil {
		return nil, "", err
	}
	if lib == nil {
		if setup == nil {
			return nil, "", errNotSetUp
		}
		if lib, home, err = setup(); err != nil {
			return nil, "", &librarySetupError{err}
		}
	}
	// Changed on a copy: a change that is refused, or will not store, leaves
	// the remembered document as it was.
	data, err := lib.Encode()
	if err != nil {
		return nil, "", err
	}
	next, err := gallery.ParseLibrary(data)
	if err != nil {
		return nil, "", err
	}
	if err := change(next); err != nil {
		return nil, "", &libraryChangeError{err}
	}
	if err := s.saveLibrary(ctx, v, scope, home, next); err != nil {
		return nil, "", err
	}
	return next, home, nil
}

// librarySetupError and libraryChangeError mark an error as the request's
// own doing — a setup or a change that was refused — rather than the
// vault's.
type librarySetupError struct{ error }
type libraryChangeError struct{ error }

func (e *librarySetupError) Unwrap() error  { return e.error }
func (e *libraryChangeError) Unwrap() error { return e.error }

// changeLibrary is editLibrary for a request: the same write, answered.
func (s *Server) changeLibrary(w http.ResponseWriter, r *http.Request, status int,
	setup func() (*gallery.Library, string, error), change func(*gallery.Library) error) {
	ctx, cancel := contextWithTimeout(r, 5*time.Minute)
	defer cancel()
	v, _ := s.Vault()
	scope := requestScope(r)

	next, home, err := s.editLibrary(ctx, v, scope, setup, change)
	var refused *libraryChangeError
	var unset *librarySetupError
	switch {
	case err == nil:
		s.tellImmich(scope)
		writeJSON(w, status, s.viewOfLibrary(v, scope, next, home))
	case errors.Is(err, errNotSetUp):
		writeError(w, http.StatusConflict, err.Error(), "NOT_SET_UP")
	case errors.As(err, &unset):
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
	case errors.As(err, &refused) && errors.Is(err, gallery.ErrNoAlbum):
		writeError(w, http.StatusNotFound, err.Error(), "NO_ALBUM")
	case errors.As(err, &refused) && errors.Is(err, gallery.ErrAlbumExists):
		writeError(w, http.StatusConflict, err.Error(), "ALBUM_EXISTS")
	case errors.As(err, &refused):
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
	default:
		vaultErrorResponse(w, err)
	}
}

// handleGallerySettings sets the gallery up, or changes its settings. The
// first call names the home folder, which is where the Library is kept from
// then on; it is made if it is not there.
func (s *Server) handleGallerySettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Home        string   `json:"home"`
		Folders     []string `json:"folders"`
		UploadRoot  string   `json:"upload_root"`
		LargeThumbs bool     `json:"large_thumbs"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	scope := requestScope(r)
	settings := gallery.Settings{Folders: req.Folders, UploadRoot: req.UploadRoot, LargeThumbs: req.LargeThumbs}

	s.changeLibrary(w, r, http.StatusOK,
		func() (*gallery.Library, string, error) {
			if strings.TrimSpace(req.Home) == "" {
				return nil, "", errors.New("choose the folder your photos are in")
			}
			home := vault.CleanDir(req.Home)
			lib := gallery.NewLibrary(home)
			if len(settings.Folders) == 0 {
				settings.Folders = lib.Settings.Folders
			}
			if strings.TrimSpace(settings.UploadRoot) == "" {
				settings.UploadRoot = lib.Settings.UploadRoot
			}
			return lib, home, nil
		},
		func(lib *gallery.Library) error {
			if err := lib.SetSettings(settings); err != nil {
				return err
			}
			// The upload root has to exist before anything is filed in it.
			return v.Mkdirs(scope, []string{lib.Settings.UploadRoot})
		})
}

// handleGalleryRoot names the folder photos are filed under: the one setting
// of the gallery's that SAND Vault changes, so the root is somebody's choice
// whether or not SAND Gallery was ever opened. On a vault with no gallery it
// sets one up there — which is all an Immich app's first upload would have
// done, at a folder nobody chose. On one that has a gallery it moves the
// upload root and shows the folder in the timeline (gallery.SetRoot);
// nothing already stored is moved either way.
func (s *Server) handleGalleryRoot(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Root string `json:"root"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	if strings.TrimSpace(req.Root) == "" {
		writeError(w, http.StatusBadRequest, "choose the folder your photos go in", "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	scope := requestScope(r)

	s.changeLibrary(w, r, http.StatusOK,
		func() (*gallery.Library, string, error) {
			home := vault.CleanDir(req.Root)
			return gallery.NewLibrary(home), home, nil
		},
		func(lib *gallery.Library) error {
			if err := lib.SetRoot(req.Root); err != nil {
				return err
			}
			return v.Mkdirs(scope, []string{lib.Settings.UploadRoot})
		})
}

func newAlbumID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// refsFor turns file IDs from a request into references, with the path each
// file has now. An ID that names no picture is refused: an album of things
// that are not there helps nobody.
func refsFor(v *vault.Vault, ids []string) ([]gallery.Ref, error) {
	refs := make([]gallery.Ref, 0, len(ids))
	for _, id := range ids {
		e, err := v.Entry(id)
		if err != nil {
			return nil, fmt.Errorf("no such file: %s", id)
		}
		if gallery.KindOf(e.Name, e.MIME) == gallery.NotMedia {
			return nil, fmt.Errorf("%s is not a picture or a video", e.Name)
		}
		refs = append(refs, gallery.Ref{ID: e.ID, Path: vault.JoinPath(e.Dir, e.Name)})
	}
	return refs, nil
}

// handleAlbumCreate makes an album, with pictures in it if the request names
// any.
func (s *Server) handleAlbumCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string   `json:"name"`
		Items []string `json:"items"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	s.changeLibrary(w, r, http.StatusCreated, nil, func(lib *gallery.Library) error {
		id, err := newAlbumID()
		if err != nil {
			return err
		}
		refs, err := refsFor(v, req.Items)
		if err != nil {
			return err
		}
		now := time.Now()
		if _, err := lib.CreateAlbum(id, req.Name, now); err != nil {
			return err
		}
		_, err = lib.Add(id, refs, now)
		return err
	})
}

// handleAlbumUpdate renames an album or chooses its cover.
func (s *Server) handleAlbumUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  *string `json:"name"`
		Cover *string `json:"cover"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	id := r.PathValue("id")
	s.changeLibrary(w, r, http.StatusOK, nil, func(lib *gallery.Library) error {
		now := time.Now()
		if req.Name != nil {
			if err := lib.RenameAlbum(id, *req.Name, now); err != nil {
				return err
			}
		}
		if req.Cover != nil {
			return lib.SetCover(id, *req.Cover, now)
		}
		_, err := lib.Album(id)
		return err
	})
}

// handleAlbumDelete removes an album and leaves every picture where it is.
func (s *Server) handleAlbumDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.changeLibrary(w, r, http.StatusOK, nil, func(lib *gallery.Library) error { return lib.DeleteAlbum(id) })
}

// handleAlbumItemsChange adds pictures to an album or takes them out.
func (s *Server) handleAlbumItemsChange(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	id := r.PathValue("id")
	v, _ := s.Vault()
	s.changeLibrary(w, r, http.StatusOK, nil, func(lib *gallery.Library) error {
		refs, err := refsFor(v, req.Add)
		if err != nil {
			return err
		}
		now := time.Now()
		if _, err := lib.Add(id, refs, now); err != nil {
			return err
		}
		_, err = lib.Remove(id, req.Remove, now)
		return err
	})
}

// handleAlbumItems lists the pictures in an album, newest first.
func (s *Server) handleAlbumItems(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := contextWithTimeout(r, 2*time.Minute)
	defer cancel()
	v, _ := s.Vault()
	scope := requestScope(r)

	s.gallery.mu.Lock()
	lib, home, err := s.loadLibrary(ctx, v, scope)
	s.gallery.mu.Unlock()
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	if lib == nil {
		writeError(w, http.StatusNotFound, gallery.ErrNoAlbum.Error(), "NO_ALBUM")
		return
	}
	album, err := lib.Album(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error(), "NO_ALBUM")
		return
	}
	items := album.Resolve(resolver(v, scope, home))
	sort.SliceStable(items, func(i, j int) bool { return items[i].Taken.After(items[j].Taken) })
	writeJSON(w, http.StatusOK, map[string]any{"album": viewOfAlbum(album, items), "items": items})
}

// timelineFor builds the timeline a request asks for, or answers the request
// itself and returns nil.
func (s *Server) timelineFor(w http.ResponseWriter, r *http.Request) *gallery.Timeline {
	ctx, cancel := contextWithTimeout(r, 2*time.Minute)
	defer cancel()
	v, _ := s.Vault()
	scope := requestScope(r)

	s.gallery.mu.Lock()
	lib, home, err := s.loadLibrary(ctx, v, scope)
	s.gallery.mu.Unlock()
	if err != nil {
		vaultErrorResponse(w, err)
		return nil
	}
	if lib == nil {
		writeError(w, http.StatusConflict, "the gallery has not been set up in this vault", "NOT_SET_UP")
		return nil
	}
	return gallery.NewTimeline(galleryItems(v, scope, home, lib.Settings.Folders), galleryZone(r.URL.Query().Get("tz")))
}

// handleTimeline lists the months that hold pictures and how many each holds:
// enough to lay the whole timeline out and scroll to any year before a single
// picture of it has been asked for.
func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	tl := s.timelineFor(w, r)
	if tl == nil {
		return
	}
	months := tl.Months()
	if months == nil {
		months = []gallery.Month{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": tl.Len(), "months": months})
}

// handleTimelineMonth lists one month's pictures, newest first.
func (s *Server) handleTimelineMonth(w http.ResponseWriter, r *http.Request) {
	tl := s.timelineFor(w, r)
	if tl == nil {
		return
	}
	items := tl.Month(r.PathValue("month"))
	if items == nil {
		items = []gallery.Item{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleGalleryFile says what the gallery knows about one picture beyond what
// the timeline listed: which albums it is in.
func (s *Server) handleGalleryFile(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := contextWithTimeout(r, 2*time.Minute)
	defer cancel()
	v, _ := s.Vault()
	scope := requestScope(r)

	s.gallery.mu.Lock()
	lib, _, err := s.loadLibrary(ctx, v, scope)
	s.gallery.mu.Unlock()
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	albums := []string{}
	if lib != nil {
		albums = lib.AlbumsOf(r.PathValue("id"))
	}
	writeJSON(w, http.StatusOK, map[string]any{"albums": albums})
}

// handleGalleryUpload stores new pictures under the upload root, each in the
// folder of the year and month it was taken: <root>/2026/December. It is the
// vault's own upload with the destination worked out here — the same form,
// the same thumbnails, the same answer — so the year-and-month rule lives in
// one place, whichever app sends the picture.
//
// The date is the one the form gives for the file (mod-N, in milliseconds),
// read in the sender's time zone (tz, minutes east of UTC); a file sent with
// no date is filed under today.
func (s *Server) handleGalleryUpload(w http.ResponseWriter, r *http.Request) {
	maxUpload := s.MaxUploadSize
	if maxUpload <= 0 {
		maxUpload = DefaultMaxUploadSize
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		// The vault's handler reads the same failure and words it properly.
		s.handleFilesUpload(w, r)
		return
	}

	ctx, cancel := contextWithTimeout(r, 2*time.Minute)
	v, _ := s.Vault()
	s.gallery.mu.Lock()
	lib, _, err := s.loadLibrary(ctx, v, requestScope(r))
	s.gallery.mu.Unlock()
	cancel()
	if err != nil {
		r.MultipartForm.RemoveAll()
		vaultErrorResponse(w, err)
		return
	}
	if lib == nil {
		r.MultipartForm.RemoveAll()
		writeError(w, http.StatusConflict, "the gallery has not been set up in this vault", "NOT_SET_UP")
		return
	}

	zone := galleryZone(r.FormValue("tz"))
	now := time.Now()
	for i, fh := range r.MultipartForm.File["files[]"] {
		taken := formModTime(r, i)
		if taken.IsZero() {
			taken = now
		}
		r.MultipartForm.Value[fmt.Sprintf("rel-%d", i)] = []string{gallery.UploadRel(taken, zone) + "/" + fh.Filename}
	}
	r.Form.Set("path", lib.Settings.UploadRoot)
	s.handleFilesUpload(w, r)
}

// galleryHome is the home folder of the gallery a request is for, or an
// answer already written and "".
func (s *Server) galleryHome(w http.ResponseWriter, r *http.Request) string {
	ctx, cancel := contextWithTimeout(r, 2*time.Minute)
	defer cancel()
	v, _ := s.Vault()
	s.gallery.mu.Lock()
	lib, home, err := s.loadLibrary(ctx, v, requestScope(r))
	s.gallery.mu.Unlock()
	if err != nil {
		vaultErrorResponse(w, err)
		return ""
	}
	if lib == nil {
		writeError(w, http.StatusConflict, "the gallery has not been set up in this vault", "NOT_SET_UP")
		return ""
	}
	return home
}

// previewEntry finds the stored preview of a file, or nil.
func previewEntry(v *vault.Vault, scope vault.Scope, home, id string) *vault.Entry {
	dir, name := gallery.PreviewPath(home, id)
	e, err := v.EntryByPath(scope, vault.JoinPath(dir, name))
	if err != nil {
		return nil
	}
	return e
}

// heldKey is a file's name and size as one key.
func heldKey(name string, size int64) string {
	return strconv.FormatInt(size, 10) + "/" + name
}

// handleGalleryPreview serves the larger preview of a picture. It is a
// picture of the file's contents, so it is given only where the file itself
// would be: a restricted file's preview is as shut as the file.
func (s *Server) handleGalleryPreview(w http.ResponseWriter, r *http.Request) {
	home := s.galleryHome(w, r)
	if home == "" {
		return
	}
	v, _ := s.Vault()
	id := r.PathValue("id")
	if err := v.CheckReadable(id); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	entry := previewEntry(v, requestScope(r), home, id)
	if entry == nil {
		writeError(w, http.StatusNotFound, "no preview is stored for this file", "NO_PREVIEW")
		return
	}
	ctx, cancel := contextWithTimeout(r, 2*time.Minute)
	defer cancel()
	src, _, err := v.OpenSequential(ctx, entry.ID)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	data, err := io.ReadAll(io.LimitReader(src, thumb.MaxInputBytes))
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}

// handleGalleryPreviewSet stores the larger preview of a picture, which the
// app drew — the browser is where a HEIC can be decoded. It is re-encoded
// here to the size a preview is, as a thumbnail is, so what is stored is an
// image of that size whatever was sent. Only kept when the gallery's settings
// ask for larger thumbnails, and never for a restricted file.
func (s *Server) handleGalleryPreviewSet(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, thumb.MaxInputBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not read the image", "BAD_REQUEST")
		return
	}

	ctx, cancel := contextWithTimeout(r, 5*time.Minute)
	defer cancel()
	v, _ := s.Vault()
	scope := requestScope(r)
	id := r.PathValue("id")

	s.gallery.mu.Lock()
	lib, home, err := s.loadLibrary(ctx, v, scope)
	s.gallery.mu.Unlock()
	switch {
	case err != nil:
		vaultErrorResponse(w, err)
		return
	case lib == nil:
		writeError(w, http.StatusConflict, "the gallery has not been set up in this vault", "NOT_SET_UP")
		return
	case !lib.Settings.LargeThumbs:
		writeError(w, http.StatusConflict, "larger thumbnails are turned off in the gallery's settings", "PREVIEWS_OFF")
		return
	}

	entry, err := v.Entry(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error(), "NOT_FOUND")
		return
	}
	if gallery.KindOf(entry.Name, entry.MIME) != gallery.Picture {
		writeError(w, http.StatusBadRequest, entry.Name+" is not a picture", "BAD_REQUEST")
		return
	}
	if restricted, err := v.Restricted(id); err != nil || restricted {
		writeError(w, http.StatusForbidden, "a restricted file keeps no preview", "RESTRICTED")
		return
	}

	picture, err := thumb.Fit(data, gallery.PreviewEdge)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_IMAGE")
		return
	}
	dir, name := gallery.PreviewPath(home, id)
	if err := v.Mkdirs(scope, []string{dir}); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	if _, _, err := v.Upload(ctx, scope, dir, name, picture, vault.UploadOptions{Overwrite: true}); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "stored", "size": len(picture)})
}

// handleGalleryFileDelete erases a picture from the vault, and the preview
// the gallery kept of it. The file is deleted exactly as DELETE
// /api/files/{id} deletes it; the preview goes after, and one that will not
// go is left for the next tidy rather than failing a delete that has
// already happened.
func (s *Server) handleGalleryFileDelete(w http.ResponseWriter, r *http.Request) {
	v, _ := s.Vault()
	var preview *vault.Entry
	ctx, cancel := contextWithTimeout(r, time.Minute)
	s.gallery.mu.Lock()
	if lib, home, err := s.loadLibrary(ctx, v, requestScope(r)); err == nil && lib != nil {
		preview = previewEntry(v, requestScope(r), home, r.PathValue("id"))
	}
	s.gallery.mu.Unlock()
	cancel()

	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	s.handleFileDelete(rec, r)
	if rec.status != http.StatusOK || preview == nil {
		return
	}
	detached, cancel := detachedContextWithTimeout(r, 5*time.Minute)
	defer cancel()
	v.Delete(detached, preview.ID)
}

// statusRecorder notes the status a handler answered with.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// galleryUploadCheck asks, before a backup sends anything, which of a
// device's files the vault already holds.
type galleryUploadCheck struct {
	// TZ is the device's offset from UTC in minutes, as an upload gives it.
	TZ    int `json:"tz"`
	Files []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
		// Mod is when it was taken, in milliseconds since the epoch.
		Mod int64 `json:"mod"`
	} `json:"files"`
}

// maxUploadCheck bounds one question: a phone asks in pages.
const maxUploadCheck = 2000

// handleGalleryUploadCheck answers, for each file a device means to back up,
// whether the vault already holds it: a file of that name and that size at
// the place an upload of it would be filed. It is what lets a backup start
// again — after a reinstall, or on a second phone signed in to the same
// library — without sending everything twice, and what it reads is the index,
// so asking costs no cloud a request.
func (s *Server) handleGalleryUploadCheck(w http.ResponseWriter, r *http.Request) {
	var req galleryUploadCheck
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body", "BAD_REQUEST")
		return
	}
	if len(req.Files) > maxUploadCheck {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("ask about at most %d files at a time", maxUploadCheck), "BAD_REQUEST")
		return
	}
	ctx, cancel := contextWithTimeout(r, 2*time.Minute)
	defer cancel()
	v, _ := s.Vault()
	scope := requestScope(r)
	s.gallery.mu.Lock()
	lib, home, err := s.loadLibrary(ctx, v, scope)
	s.gallery.mu.Unlock()
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	if lib == nil {
		writeError(w, http.StatusConflict, "the gallery has not been set up in this vault", "NOT_SET_UP")
		return
	}

	zone := galleryZone(strconv.Itoa(req.TZ))
	held := make([]bool, len(req.Files))
	// elsewhere is every picture on the timeline by name and size, made only
	// if some file is not where an upload would put it.
	var elsewhere map[string]bool
	for i, f := range req.Files {
		if f.Name == "" || f.Mod <= 0 {
			continue
		}
		dir := gallery.UploadDir(lib.Settings.UploadRoot, time.UnixMilli(f.Mod), zone)
		if e, err := v.EntryByPath(scope, vault.JoinPath(dir, f.Name)); err == nil && e != nil && e.Size == f.Size {
			held[i] = true
			continue
		}
		// Not there — but another app may have filed the same picture under
		// another month: an Immich app sends the date the picture was
		// taken, not the file's, and its months are cut in the server's
		// time zone, not the phone's. A file of this name and this exact
		// size anywhere on the timeline is that picture.
		if elsewhere == nil {
			elsewhere = map[string]bool{}
			for _, it := range galleryItems(v, scope, home, lib.Settings.Folders) {
				elsewhere[heldKey(it.Name, it.Size)] = true
			}
		}
		held[i] = elsewhere[heldKey(f.Name, f.Size)]
	}
	writeJSON(w, http.StatusOK, map[string]any{"held": held})
}
