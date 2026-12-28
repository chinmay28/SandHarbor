package gallery

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestKindOf(t *testing.T) {
	for _, c := range []struct {
		name, mime string
		want       Kind
	}{
		{"IMG_1.HEIC", "", Picture},
		{"a.jpg", "application/octet-stream", Picture},
		{"clip.MOV", "", Video},
		{"notes.txt", "image/png", Picture}, // typed as an image by whoever stored it
		{"logo.svg", "image/svg+xml", NotMedia},
		{"notes.txt", "text/plain", NotMedia},
		{"scan", "image/jpeg", Picture},
		{"film", "video/mp4", Video},
		{"README", "", NotMedia},
	} {
		if got := KindOf(c.name, c.mime); got != c.want {
			t.Errorf("KindOf(%q, %q) = %v, want %v", c.name, c.mime, got, c.want)
		}
	}
}

func at(s string) time.Time {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return v
}

func TestTimelineOrdersNewestFirstAndFilesByMonthInTheViewersZone(t *testing.T) {
	west := time.FixedZone("west", -8*3600)
	tl := NewTimeline([]Item{
		{ID: "nov", Dir: "/p", Name: "n.jpg", Taken: at("2026-11-03T10:00:00Z")},
		// 06:00 UTC on 1 Dec is still 30 Nov eight hours west.
		{ID: "edge", Dir: "/p", Name: "e.jpg", Taken: at("2026-12-01T06:00:00Z")},
		{ID: "dec", Dir: "/p", Name: "d.jpg", Taken: at("2026-12-24T16:00:00Z")},
		{ID: "meta", Dir: "/p/.sand-gallery/x", Name: "m.jpg", Taken: at("2026-12-25T00:00:00Z")},
		{ID: "old", Dir: "/q", Name: "o.jpg", Taken: at("2019-07-01T00:00:00Z")},
	}, west)

	if tl.Len() != 4 {
		t.Fatalf("Len = %d, want 4 (the gallery's own folder is not shown)", tl.Len())
	}
	want := []Month{{"2026-12", 1}, {"2026-11", 2}, {"2019-06", 1}}
	if got := tl.Months(); !reflect.DeepEqual(got, want) {
		t.Errorf("Months = %v, want %v", got, want)
	}
	ids := func(items []Item) string {
		var s []string
		for _, it := range items {
			s = append(s, it.ID)
		}
		return strings.Join(s, ",")
	}
	if got := ids(tl.Month("2026-11")); got != "edge,nov" {
		t.Errorf("November = %s, want edge,nov", got)
	}
	if got := tl.Month("2026-10"); got != nil {
		t.Errorf("an empty month = %v, want nil", got)
	}
	if got := ids(NewTimeline(nil, nil).Month("2026-11")); got != "" {
		t.Errorf("empty timeline month = %q", got)
	}
}

func TestTimelineBreaksTiesByPath(t *testing.T) {
	same := at("2026-01-01T00:00:00Z")
	a := NewTimeline([]Item{{ID: "b", Dir: "/p", Name: "b.jpg", Taken: same}, {ID: "a", Dir: "/p", Name: "a.jpg", Taken: same}}, nil)
	if got := a.Month("2026-01"); got[0].ID != "a" || got[1].ID != "b" {
		t.Errorf("order = %v", got)
	}
}

func TestUnder(t *testing.T) {
	folders := []string{"/Photos", "/Scans/Old prints"}
	for dir, want := range map[string]bool{
		"/Photos": true, "/Photos/2026/12": true, "/Photos2": false,
		"/Scans": false, "/Scans/Old prints/a": true, "/": false,
	} {
		if got := Under(dir, folders); got != want {
			t.Errorf("Under(%q) = %v, want %v", dir, got, want)
		}
	}
	if !Under("/anything", []string{"/"}) {
		t.Error("everything is under the root")
	}
}

func TestUploadDir(t *testing.T) {
	west := time.FixedZone("west", -8*3600)
	for _, c := range []struct {
		root string
		at   string
		zone *time.Location
		want string
	}{
		{"/Photos/Phone", "2026-12-24T08:12:33Z", nil, "/Photos/Phone/2026/December"},
		{"/", "2026-03-01T00:00:00Z", nil, "/2026/March"},
		// New Year's Eve at home, already January in UTC.
		{"/Photos", "2027-01-01T03:00:00Z", west, "/Photos/2026/December"},
	} {
		if got := UploadDir(c.root, at(c.at), c.zone); got != c.want {
			t.Errorf("UploadDir(%q, %s) = %q, want %q", c.root, c.at, got, c.want)
		}
	}
}

func TestLibraryPathAndHome(t *testing.T) {
	if got := LibraryPath("/Photos"); got != "/Photos/.sand-gallery/gallery.json" {
		t.Errorf("LibraryPath = %q", got)
	}
	if got := LibraryPath("/"); got != "/.sand-gallery/gallery.json" {
		t.Errorf("LibraryPath(/) = %q", got)
	}
	for p, want := range map[string]string{
		"/Photos/.sand-gallery/gallery.json": "/Photos",
		"/.sand-gallery/gallery.json":        "/",
	} {
		if got, ok := HomeOf(p); !ok || got != want {
			t.Errorf("HomeOf(%q) = %q, %v", p, got, ok)
		}
	}
	for _, p := range []string{"/Photos/gallery.json", "/Photos/.sand-gallery/other.json", "/gallery.json"} {
		if _, ok := HomeOf(p); ok {
			t.Errorf("HomeOf(%q) took it for a library", p)
		}
	}
}

func TestAlbums(t *testing.T) {
	now := at("2026-12-24T00:00:00Z")
	later := now.Add(time.Hour)
	lib := NewLibrary("Photos")
	if lib.Settings.UploadRoot != "/Photos" || lib.Settings.Folders[0] != "/Photos" {
		t.Fatalf("NewLibrary settings = %+v", lib.Settings)
	}

	tahoe, err := lib.CreateAlbum("a1", "  Tahoe   2026 ", now)
	if err != nil || tahoe.Name != "Tahoe 2026" {
		t.Fatalf("CreateAlbum = %+v, %v", tahoe, err)
	}
	if _, err := lib.CreateAlbum("a2", "tahoe 2026", now); err != ErrAlbumExists {
		t.Errorf("a second album of the same name: %v", err)
	}
	if _, err := lib.CreateAlbum("a1", "Other", now); err == nil {
		t.Error("a reused ID was accepted")
	}
	if _, err := lib.CreateAlbum("a3", "   ", now); err == nil {
		t.Error("a blank name was accepted")
	}
	if _, err := lib.CreateAlbum("a2", "Family", now); err != nil {
		t.Fatal(err)
	}

	refs := []Ref{{ID: "f1", Path: "/Photos/a.jpg"}, {ID: "f2", Path: "/Photos/b.jpg"}, {ID: ""}}
	if n, err := lib.Add("a1", refs, now); err != nil || n != 2 {
		t.Fatalf("Add = %d, %v", n, err)
	}
	if n, _ := lib.Add("a1", refs[:1], later); n != 0 {
		t.Errorf("adding a picture twice added %d", n)
	}
	// The same picture in a second album: a link, not a move.
	if n, _ := lib.Add("a2", refs[:1], later); n != 1 {
		t.Errorf("linking into a second album added %d", n)
	}
	if got := lib.AlbumsOf("f1"); !reflect.DeepEqual(got, []string{"a1", "a2"}) {
		t.Errorf("AlbumsOf(f1) = %v", got)
	}
	if got := lib.AlbumsOf("nobody"); len(got) != 0 || got == nil {
		t.Errorf("AlbumsOf(nobody) = %#v, want an empty list", got)
	}
	if _, err := lib.Add("nope", refs, now); err != ErrNoAlbum {
		t.Errorf("Add to a missing album: %v", err)
	}

	if err := lib.SetCover("a1", "f9", now); err == nil {
		t.Error("a cover from outside the album was accepted")
	}
	if err := lib.SetCover("a1", "f2", now); err != nil {
		t.Fatal(err)
	}
	if n, _ := lib.Remove("a1", []string{"f2", "zz"}, later); n != 1 {
		t.Errorf("Remove = %d, want 1", n)
	}
	if tahoe.Cover != "" || len(tahoe.Items) != 1 || !tahoe.Updated.Equal(later) {
		t.Errorf("after removing the cover: %+v", tahoe)
	}

	if err := lib.RenameAlbum("a2", "Tahoe 2026", later); err != ErrAlbumExists {
		t.Errorf("renaming onto another album: %v", err)
	}
	if err := lib.RenameAlbum("a2", "family", later); err != nil {
		t.Errorf("renaming an album to its own name in another case: %v", err)
	}

	// Round trip, then resolve: by ID, by path for a rebuilt index, and a
	// file that is gone is left out without being forgotten.
	data, err := lib.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseLibrary(data)
	if err != nil {
		t.Fatal(err)
	}
	lib.Add("a1", []Ref{{ID: "gone", Path: "/Photos/gone.jpg"}, {ID: "old-id", Path: "/Photos/moved.jpg"}}, later)
	a, _ := lib.Album("a1")
	items := a.Resolve(func(r Ref) (Item, bool) {
		switch {
		case r.ID == "f1":
			return Item{ID: "f1"}, true
		case r.Path == "/Photos/moved.jpg":
			return Item{ID: "new-id"}, true
		}
		return Item{}, false
	})
	if len(items) != 2 || items[0].ID != "f1" || items[1].ID != "new-id" || len(a.Items) != 3 {
		t.Errorf("Resolve = %v, album keeps %d refs", items, len(a.Items))
	}
	if b, _ := back.Album("a2"); b == nil || b.Name != "family" || len(b.Items) != 1 {
		t.Errorf("round trip lost album a2: %+v", b)
	}

	if err := lib.DeleteAlbum("a1"); err != nil || len(lib.Albums) != 1 {
		t.Errorf("DeleteAlbum: %v, %d left", err, len(lib.Albums))
	}
	if err := lib.DeleteAlbum("a1"); err != ErrNoAlbum {
		t.Errorf("deleting twice: %v", err)
	}
}

func TestParseLibrary(t *testing.T) {
	if _, err := ParseLibrary([]byte(`{"version": 99}`)); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("a newer format: %v", err)
	}
	if _, err := ParseLibrary([]byte(`not json`)); err == nil {
		t.Error("garbage was accepted")
	}
	if _, err := ParseLibrary([]byte(`{"albums":[{"name":"x"}]}`)); err == nil {
		t.Error("an album with no ID was accepted")
	}
	lib, err := ParseLibrary([]byte(`{"albums":[{"id":"a","name":"x"}]}`))
	if err != nil || lib.Albums[0].Items == nil || lib.Version != 1 {
		t.Errorf("a sparse document: %+v, %v", lib, err)
	}
}

func TestSetSettings(t *testing.T) {
	lib := NewLibrary("/Photos")
	err := lib.SetSettings(Settings{Folders: []string{"Photos/", "/Photos", "/Scans/Old prints"}, UploadRoot: "/Photos/Phone/", LargeThumbs: true})
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{Folders: []string{"/Photos", "/Scans/Old prints"}, UploadRoot: "/Photos/Phone", LargeThumbs: true}
	if !reflect.DeepEqual(lib.Settings, want) {
		t.Errorf("settings = %+v, want %+v", lib.Settings, want)
	}
	for _, bad := range []Settings{
		{Folders: nil, UploadRoot: "/Photos"},
		{Folders: []string{"/Photos"}, UploadRoot: " "},
		{Folders: []string{"/Photos/.sand-gallery"}, UploadRoot: "/Photos"},
		{Folders: []string{"/Photos"}, UploadRoot: "/Photos/.sand-gallery/x"},
	} {
		if err := lib.SetSettings(bad); err == nil {
			t.Errorf("SetSettings(%+v) accepted", bad)
		}
	}
	if !reflect.DeepEqual(lib.Settings, want) {
		t.Error("a refused change altered the settings")
	}
}

func TestSetRoot(t *testing.T) {
	lib := NewLibrary("/Photos")
	lib.Settings.LargeThumbs = true

	// Below a folder already shown: only where uploads go changes.
	if err := lib.SetRoot(" /Photos/Timeline/ "); err != nil {
		t.Fatal(err)
	}
	if lib.Settings.UploadRoot != "/Photos/Timeline" || len(lib.Settings.Folders) != 1 || !lib.Settings.LargeThumbs {
		t.Errorf("settings = %+v", lib.Settings)
	}

	// Somewhere the timeline does not look: it is shown as well, and what was
	// shown still is.
	if err := lib.SetRoot("/Camera"); err != nil {
		t.Fatal(err)
	}
	if got := lib.Settings; got.UploadRoot != "/Camera" || len(got.Folders) != 2 || got.Folders[0] != "/Photos" || got.Folders[1] != "/Camera" {
		t.Errorf("settings = %+v", got)
	}

	// A refusal leaves everything as it was.
	for _, bad := range []string{"", "  ", "/Photos/" + MetaDir} {
		if err := lib.SetRoot(bad); err == nil {
			t.Errorf("SetRoot(%q) was accepted", bad)
		}
	}
	if got := lib.Settings; got.UploadRoot != "/Camera" || len(got.Folders) != 2 {
		t.Errorf("after refusals, settings = %+v", got)
	}
}

func TestPreviewPaths(t *testing.T) {
	dir, name := PreviewPath("/Photos", "AB12cd")
	if dir != "/Photos/.sand-gallery/previews/ab" || name != "AB12cd.jpg" {
		t.Errorf("PreviewPath = %q, %q", dir, name)
	}
	if dir, _ := PreviewPath("/", "x"); dir != "/.sand-gallery/previews/00" {
		t.Errorf("a short ID fans out to %q", dir)
	}
	if id, ok := PreviewOf("AB12cd.jpg"); !ok || id != "AB12cd" {
		t.Errorf("PreviewOf = %q, %v", id, ok)
	}
	for _, bad := range []string{".jpg", "notes.txt", ""} {
		if _, ok := PreviewOf(bad); ok {
			t.Errorf("PreviewOf(%q) took it for a preview", bad)
		}
	}
	// A preview is never itself shown as a picture.
	tl := NewTimeline([]Item{{ID: "p", Dir: dir, Name: name}}, nil)
	if tl.Len() != 0 {
		t.Error("a preview appeared on the timeline")
	}
}
