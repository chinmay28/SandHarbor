package gallery

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

// LibraryFile is the name of the Library document inside MetaDir.
const LibraryFile = "gallery.json"

// libraryVersion is the document format written. A newer one is refused
// rather than rewritten, so an old server never drops what a new one added.
const libraryVersion = 1

const (
	maxAlbums    = 2000
	maxAlbumName = 120
)

var (
	ErrNoAlbum     = errors.New("no such album")
	ErrAlbumExists = errors.New("an album with that name already exists")
)

// Library is the gallery's own document: its settings and its albums. It is
// stored in the vault at <home>/.sand-gallery/gallery.json, so every device
// that opens the vault sees the same albums.
type Library struct {
	Version  int      `json:"version"`
	Settings Settings `json:"settings"`
	Albums   []*Album `json:"albums"`
}

// Settings is what a gallery has been told about the vault it shows.
type Settings struct {
	// Folders are the vault folders whose pictures the timeline shows.
	Folders []string `json:"folders"`
	// UploadRoot is the folder new pictures are filed under, by year and month.
	UploadRoot string `json:"upload_root"`
	// LargeThumbs asks for a second, larger thumbnail of each picture to be
	// kept as well as the vault's own.
	LargeThumbs bool `json:"large_thumbs"`
}

// Album is a named list of pictures. A picture is in an album by reference:
// it stays where it is stored, and can be in any number of albums.
type Album struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	// Cover is the file ID of the picture the album is drawn with; empty is
	// the newest picture in it.
	Cover string `json:"cover,omitempty"`
	Items []Ref  `json:"items"`
}

// Ref points at one stored file. The ID is how it is found; the path is what
// it was called when it was added, which finds it again in a vault whose
// index was rebuilt with new IDs, and lets a person read the document.
type Ref struct {
	ID    string    `json:"id"`
	Path  string    `json:"path"`
	Added time.Time `json:"added"`
}

// NewLibrary is the document for a gallery whose home folder is home: it
// shows that folder and files new pictures in it.
func NewLibrary(home string) *Library {
	home = cleanDir(home)
	return &Library{
		Version:  libraryVersion,
		Settings: Settings{Folders: []string{home}, UploadRoot: home},
		Albums:   []*Album{},
	}
}

// ParseLibrary reads a stored document.
func ParseLibrary(data []byte) (*Library, error) {
	var lib Library
	if err := json.Unmarshal(data, &lib); err != nil {
		return nil, fmt.Errorf("the gallery's library cannot be read: %w", err)
	}
	if lib.Version > libraryVersion {
		return nil, fmt.Errorf("the gallery's library was written by a newer SAND (format %d, this one reads %d)",
			lib.Version, libraryVersion)
	}
	lib.Version = libraryVersion
	if lib.Albums == nil {
		lib.Albums = []*Album{}
	}
	for _, a := range lib.Albums {
		if a == nil || a.ID == "" {
			return nil, errors.New("the gallery's library holds an album with no ID")
		}
		if a.Items == nil {
			a.Items = []Ref{}
		}
	}
	return &lib, nil
}

// Encode is the document as it is stored.
func (l *Library) Encode() ([]byte, error) {
	return json.MarshalIndent(l, "", "  ")
}

// SetSettings replaces the settings, after cleaning the paths in them.
func (l *Library) SetSettings(s Settings) error {
	if len(s.Folders) == 0 {
		return errors.New("choose at least one folder to show")
	}
	seen := map[string]bool{}
	folders := make([]string, 0, len(s.Folders))
	for _, f := range s.Folders {
		f = cleanDir(f)
		if inMetaDir(f) {
			return fmt.Errorf("%s is the gallery's own folder", f)
		}
		if !seen[f] {
			seen[f] = true
			folders = append(folders, f)
		}
	}
	root := cleanDir(s.UploadRoot)
	if strings.TrimSpace(s.UploadRoot) == "" {
		return errors.New("choose a folder for new uploads")
	}
	if inMetaDir(root) {
		return fmt.Errorf("%s is the gallery's own folder", root)
	}
	l.Settings = Settings{Folders: folders, UploadRoot: root, LargeThumbs: s.LargeThumbs}
	return nil
}

// SetRoot names the folder new pictures are filed under, and makes sure the
// timeline shows it: a folder that is already shown, or is below one that
// is, changes nothing else; any other joins the folders shown. Nothing stops
// being shown, and nothing already stored is moved.
//
// It is the one setting SAND Vault changes from outside the gallery, so it
// is the whole of what somebody has to say to answer "where do my photos
// go" — for SAND Gallery and for an Immich app alike.
func (l *Library) SetRoot(root string) error {
	if strings.TrimSpace(root) == "" {
		return errors.New("choose a folder for new uploads")
	}
	next := l.Settings
	next.UploadRoot = root
	if clean := cleanDir(root); !Under(clean, next.Folders) {
		next.Folders = append(append([]string(nil), next.Folders...), clean)
	}
	return l.SetSettings(next)
}

// Album finds an album by ID.
func (l *Library) Album(id string) (*Album, error) {
	for _, a := range l.Albums {
		if a.ID == id {
			return a, nil
		}
	}
	return nil, ErrNoAlbum
}

// CreateAlbum adds an empty album. id must be new; the caller makes it.
func (l *Library) CreateAlbum(id, name string, now time.Time) (*Album, error) {
	name, err := l.albumName(name, "")
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, errors.New("an album needs an ID")
	}
	if _, err := l.Album(id); err == nil {
		return nil, fmt.Errorf("album ID %s is already used", id)
	}
	if len(l.Albums) >= maxAlbums {
		return nil, fmt.Errorf("a gallery holds at most %d albums", maxAlbums)
	}
	a := &Album{ID: id, Name: name, Created: now.UTC(), Updated: now.UTC(), Items: []Ref{}}
	l.Albums = append(l.Albums, a)
	return a, nil
}

// RenameAlbum gives an album a new name.
func (l *Library) RenameAlbum(id, name string, now time.Time) error {
	a, err := l.Album(id)
	if err != nil {
		return err
	}
	if name, err = l.albumName(name, id); err != nil {
		return err
	}
	a.Name, a.Updated = name, now.UTC()
	return nil
}

// SetCover chooses the picture an album is drawn with; it must be in the
// album. An empty ID goes back to the newest picture.
func (l *Library) SetCover(id, fileID string, now time.Time) error {
	a, err := l.Album(id)
	if err != nil {
		return err
	}
	if fileID != "" && !a.has(fileID) {
		return errors.New("that picture is not in the album")
	}
	a.Cover, a.Updated = fileID, now.UTC()
	return nil
}

// DeleteAlbum removes an album. The pictures in it are untouched.
func (l *Library) DeleteAlbum(id string) error {
	for i, a := range l.Albums {
		if a.ID == id {
			l.Albums = append(l.Albums[:i], l.Albums[i+1:]...)
			return nil
		}
	}
	return ErrNoAlbum
}

// Add puts pictures in an album and reports how many were new to it. One
// already there is left as it was.
func (l *Library) Add(id string, refs []Ref, now time.Time) (int, error) {
	a, err := l.Album(id)
	if err != nil {
		return 0, err
	}
	added := 0
	for _, r := range refs {
		if r.ID == "" || a.has(r.ID) {
			continue
		}
		r.Added = now.UTC()
		a.Items = append(a.Items, r)
		added++
	}
	if added > 0 {
		a.Updated = now.UTC()
	}
	return added, nil
}

// Remove takes pictures out of an album and reports how many were in it.
func (l *Library) Remove(id string, fileIDs []string, now time.Time) (int, error) {
	a, err := l.Album(id)
	if err != nil {
		return 0, err
	}
	drop := map[string]bool{}
	for _, f := range fileIDs {
		drop[f] = true
	}
	kept := a.Items[:0:0]
	for _, r := range a.Items {
		if !drop[r.ID] {
			kept = append(kept, r)
		}
	}
	removed := len(a.Items) - len(kept)
	if removed > 0 {
		a.Items, a.Updated = kept, now.UTC()
		if drop[a.Cover] {
			a.Cover = ""
		}
	}
	return removed, nil
}

// AlbumsOf lists the IDs of the albums a picture is in.
func (l *Library) AlbumsOf(fileID string) []string {
	out := []string{}
	for _, a := range l.Albums {
		if a.has(fileID) {
			out = append(out, a.ID)
		}
	}
	return out
}

// Resolve turns an album's references into the items they point at, in the
// order they were added. find answers for one reference: by ID, and failing
// that by path. A reference whose file is gone is left out, and stays in the
// album in case the file comes back.
func (a *Album) Resolve(find func(Ref) (Item, bool)) []Item {
	out := make([]Item, 0, len(a.Items))
	for _, r := range a.Items {
		if it, ok := find(r); ok {
			out = append(out, it)
		}
	}
	return out
}

func (a *Album) has(fileID string) bool {
	for _, r := range a.Items {
		if r.ID == fileID {
			return true
		}
	}
	return false
}

// albumName cleans a name and refuses one another album (not except) has.
func (l *Library) albumName(name, except string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return "", errors.New("an album needs a name")
	}
	if len([]rune(name)) > maxAlbumName {
		return "", fmt.Errorf("an album's name is at most %d characters", maxAlbumName)
	}
	for _, a := range l.Albums {
		if a.ID != except && strings.EqualFold(a.Name, name) {
			return "", ErrAlbumExists
		}
	}
	return name, nil
}

// LibraryPath is where a gallery whose home folder is home keeps its Library.
func LibraryPath(home string) string {
	return joinDir(joinDir(cleanDir(home), MetaDir), LibraryFile)
}

// HomeOf is the home folder of a Library stored at p, and whether p is a
// Library's path at all.
func HomeOf(p string) (string, bool) {
	dir, file := path.Split(p)
	dir = strings.TrimSuffix(dir, "/")
	if file != LibraryFile || path.Base(dir) != MetaDir {
		return "", false
	}
	home := path.Dir(dir)
	if home == "." || home == "" {
		home = "/"
	}
	return home, true
}

func cleanDir(dir string) string {
	return path.Clean("/" + strings.TrimSpace(dir))
}
