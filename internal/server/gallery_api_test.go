package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// galleryUpload sends pictures the way SAND Gallery does: to the gallery's
// upload endpoint, each with the time it was taken and no folder at all.
func (c *testClient) galleryUpload(tz int, files map[string]time.Time) []map[string]any {
	c.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	i := 0
	for name, taken := range files {
		part, err := mw.CreateFormFile("files[]", name)
		if err != nil {
			c.t.Fatal(err)
		}
		part.Write([]byte("picture " + name))
		if !taken.IsZero() {
			mw.WriteField("mod-"+strconv.Itoa(i), strconv.FormatInt(taken.UnixMilli(), 10))
		}
		i++
	}
	mw.WriteField("tz", strconv.Itoa(tz))
	mw.Close()
	w := c.do(http.MethodPost, "/api/gallery/uploads", &buf, mw.FormDataContentType())
	if w.Code != http.StatusCreated {
		c.t.Fatalf("gallery upload: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Results []map[string]any `json:"results"`
	}
	json.Unmarshal(w.Body.Bytes(), &resp)
	return resp.Results
}

func (c *testClient) galleryGet(path string, into any) {
	c.t.Helper()
	w := c.do(http.MethodGet, path, nil, "")
	if w.Code != http.StatusOK {
		c.t.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
		c.t.Fatalf("GET %s: %v", path, err)
	}
}

type galleryBody struct {
	Configured bool   `json:"configured"`
	Home       string `json:"home"`
	Settings   struct {
		Folders     []string `json:"folders"`
		UploadRoot  string   `json:"upload_root"`
		LargeThumbs bool     `json:"large_thumbs"`
	} `json:"settings"`
	Albums []struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Count int    `json:"count"`
		Cover string `json:"cover"`
	} `json:"albums"`
}

type itemsBody struct {
	Items []struct {
		ID    string    `json:"id"`
		Dir   string    `json:"dir"`
		Name  string    `json:"name"`
		Taken time.Time `json:"taken"`
		Video bool      `json:"video"`
		Thumb bool      `json:"thumb"`
	} `json:"items"`
}

func TestGalleryIsNotSetUpUntilItIsGivenAHome(t *testing.T) {
	c := newTestClient(t)
	c.setup("correct horse battery staple", 3)

	var g galleryBody
	c.galleryGet("/api/gallery", &g)
	if g.Configured || len(g.Albums) != 0 {
		t.Fatalf("a fresh vault: %+v", g)
	}
	for _, path := range []string{"/api/gallery/timeline", "/api/gallery/timeline/2026-12"} {
		if w := c.do(http.MethodGet, path, nil, ""); w.Code != http.StatusConflict {
			t.Errorf("GET %s before setup: %d", path, w.Code)
		}
	}
	if w, _ := c.json(http.MethodPost, "/api/gallery/albums", map[string]any{"name": "Tahoe"}); w.Code != http.StatusConflict {
		t.Errorf("an album before setup: %d", w.Code)
	}
	if w, _ := c.json(http.MethodPut, "/api/gallery/settings", map[string]any{}); w.Code != http.StatusBadRequest {
		t.Errorf("setup with no home: %d", w.Code)
	}

	w, _ := c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"home": "/Photos"})
	if w.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", w.Code, w.Body.String())
	}
	c.galleryGet("/api/gallery", &g)
	if !g.Configured || g.Home != "/Photos" || g.Settings.UploadRoot != "/Photos" || strings.Join(g.Settings.Folders, ",") != "/Photos" {
		t.Errorf("after setup: %+v", g)
	}
	// The library is an ordinary file in the vault, where any device finds it.
	if names := c.names("/Photos/.sand-gallery"); names != "gallery.json" {
		t.Errorf("/Photos/.sand-gallery holds %q", names)
	}
}

func TestGalleryTimelineReadsTheVaultAsItIs(t *testing.T) {
	c := newTestClient(t)
	c.setup("correct horse battery staple", 3)

	// Pictures already in the vault, in folders of the owner's own making.
	c.mkdir("/Photos")
	c.mkdir("/Photos/Trips")
	c.mkdir("/Docs")
	c.uploadAt("lake.jpg", "/Photos/Trips", []byte("a"), time.Date(2026, 12, 19, 16, 12, 0, 0, time.UTC))
	c.uploadAt("clip.mov", "/Photos", []byte("b"), time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
	c.uploadAt("old.heic", "/Photos", []byte("c"), time.Date(2019, 7, 4, 12, 0, 0, 0, time.UTC))
	c.uploadAt("notes.txt", "/Photos", []byte("d"), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	c.uploadAt("scan.png", "/Docs", []byte("e"), time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))

	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"home": "/Photos"})

	var tl struct {
		Total  int `json:"total"`
		Months []struct {
			Key   string `json:"key"`
			Count int    `json:"count"`
		} `json:"months"`
	}
	c.galleryGet("/api/gallery/timeline", &tl)
	if tl.Total != 3 || len(tl.Months) != 2 || tl.Months[0].Key != "2026-12" || tl.Months[0].Count != 2 || tl.Months[1].Key != "2019-07" {
		t.Fatalf("timeline = %+v", tl)
	}

	var dec itemsBody
	c.galleryGet("/api/gallery/timeline/2026-12", &dec)
	if len(dec.Items) != 2 || dec.Items[0].Name != "clip.mov" || !dec.Items[0].Video ||
		dec.Items[1].Name != "lake.jpg" || dec.Items[1].Dir != "/Photos/Trips" {
		t.Errorf("December = %+v", dec.Items)
	}

	// A second folder joins the timeline without anything moving.
	w, _ := c.json(http.MethodPut, "/api/gallery/settings", map[string]any{
		"folders": []string{"/Photos", "/Docs"}, "upload_root": "/Photos/Phone", "large_thumbs": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", w.Code, w.Body.String())
	}
	c.galleryGet("/api/gallery/timeline", &tl)
	if tl.Total != 4 {
		t.Errorf("with /Docs shown, total = %d, want 4", tl.Total)
	}
	var g galleryBody
	c.galleryGet("/api/gallery", &g)
	if g.Home != "/Photos" || g.Settings.UploadRoot != "/Photos/Phone" || !g.Settings.LargeThumbs {
		t.Errorf("settings after the change: %+v", g)
	}
	if names := c.names("/Photos/Trips"); names != "lake.jpg" {
		t.Errorf("/Photos/Trips holds %q: the timeline moved something", names)
	}
}

func TestGalleryUploadsAreFiledByYearAndMonth(t *testing.T) {
	c := newTestClient(t)
	c.setup("correct horse battery staple", 3)
	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"home": "/Photos", "upload_root": "/Photos/Phone"})

	results := c.galleryUpload(-8*60, map[string]time.Time{
		"PXL_1.jpg": time.Date(2026, 12, 24, 16, 12, 33, 0, time.UTC),
		// Three in the morning UTC on New Year's Day: still December at home.
		"PXL_2.jpg": time.Date(2027, 1, 1, 3, 0, 0, 0, time.UTC),
	})
	for _, r := range results {
		if r["ok"] != true {
			t.Fatalf("upload result: %v", r)
		}
	}
	if names := c.names("/Photos/Phone/2026/December"); names != "PXL_1.jpg PXL_2.jpg" {
		t.Errorf("/Photos/Phone/2026/December holds %q", names)
	}

	// And it is on the timeline at the time it was taken, not uploaded.
	var dec itemsBody
	c.galleryGet("/api/gallery/timeline/2026-12?tz=-480", &dec)
	if len(dec.Items) != 2 || dec.Items[1].Taken.Day() != 24 {
		t.Errorf("December = %+v", dec.Items)
	}

	// A picture with no date is filed under today.
	c.galleryUpload(0, map[string]time.Time{"undated.jpg": {}})
	now := time.Now().UTC()
	if names := c.names("/Photos/Phone/" + now.Format("2006/January")); !strings.Contains(names, "undated.jpg") {
		t.Errorf("an undated upload went elsewhere: %q", names)
	}
}

func TestGalleryAlbumsLinkPicturesWithoutMovingThem(t *testing.T) {
	c := newTestClient(t)
	c.setup("correct horse battery staple", 3)
	c.mkdir("/Photos")
	lake := c.uploadAt("lake.jpg", "/Photos", []byte("a"), time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC))["id"].(string)
	hill := c.uploadAt("hill.jpg", "/Photos", []byte("b"), time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC))["id"].(string)
	doc := c.uploadAt("notes.txt", "/Photos", []byte("c"), time.Time{})["id"].(string)
	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"home": "/Photos"})

	var g galleryBody
	create := func(name string, items ...string) string {
		t.Helper()
		w := c.do(http.MethodPost, "/api/gallery/albums", jsonBody(t, map[string]any{"name": name, "items": items}), "application/json")
		if w.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, w.Code, w.Body.String())
		}
		json.Unmarshal(w.Body.Bytes(), &g)
		for _, a := range g.Albums {
			if a.Name == name {
				return a.ID
			}
		}
		t.Fatalf("album %s is not in the answer", name)
		return ""
	}
	tahoe := create("Tahoe 2026", lake, hill)
	family := create("Family", lake)

	if w, _ := c.json(http.MethodPost, "/api/gallery/albums", map[string]any{"name": "tahoe 2026"}); w.Code != http.StatusConflict {
		t.Errorf("a second album of the same name: %d", w.Code)
	}
	if w, _ := c.json(http.MethodPost, "/api/gallery/albums/"+family+"/items", map[string]any{"add": []string{doc}}); w.Code != http.StatusBadRequest {
		t.Errorf("a text file in an album: %d", w.Code)
	}
	if w, _ := c.json(http.MethodPost, "/api/gallery/albums/nope/items", map[string]any{"add": []string{lake}}); w.Code != http.StatusNotFound {
		t.Errorf("adding to a missing album: %d", w.Code)
	}

	// One picture, two albums.
	var file struct {
		Albums []string `json:"albums"`
	}
	c.galleryGet("/api/gallery/files/"+lake, &file)
	if len(file.Albums) != 2 {
		t.Errorf("lake.jpg is in %v, want both albums", file.Albums)
	}

	var album struct {
		Album struct {
			Count int    `json:"count"`
			Cover string `json:"cover"`
		} `json:"album"`
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	c.galleryGet("/api/gallery/albums/"+tahoe+"/items", &album)
	if album.Album.Count != 2 || album.Album.Cover != hill || album.Items[0].ID != hill {
		t.Errorf("Tahoe = %+v", album)
	}

	// Rename, choose a cover, take one out.
	if w, _ := c.json(http.MethodPatch, "/api/gallery/albums/"+tahoe, map[string]any{"name": "Tahoe winter", "cover": lake}); w.Code != http.StatusOK {
		t.Fatalf("rename: %d", w.Code)
	}
	if w, _ := c.json(http.MethodPost, "/api/gallery/albums/"+tahoe+"/items", map[string]any{"remove": []string{hill}}); w.Code != http.StatusOK {
		t.Fatalf("remove: %d", w.Code)
	}
	c.galleryGet("/api/gallery/albums/"+tahoe+"/items", &album)
	if album.Album.Count != 1 || album.Album.Cover != lake {
		t.Errorf("Tahoe after the change = %+v", album)
	}

	// A picture deleted from the vault drops out of its albums' counts.
	if w := c.do(http.MethodDelete, "/api/files/"+lake, nil, ""); w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	c.galleryGet("/api/gallery", &g)
	for _, a := range g.Albums {
		if a.Count != 0 {
			t.Errorf("album %s still counts %d after its picture was deleted", a.Name, a.Count)
		}
	}

	if w := c.do(http.MethodDelete, "/api/gallery/albums/"+family, nil, ""); w.Code != http.StatusOK {
		t.Fatalf("delete album: %d", w.Code)
	}
	c.galleryGet("/api/gallery", &g)
	if len(g.Albums) != 1 || g.Albums[0].Name != "Tahoe winter" {
		t.Errorf("albums = %+v", g.Albums)
	}
	// Albums never moved a file: hill.jpg is where it was put.
	if names := c.names("/Photos"); !strings.Contains(names, "hill.jpg") {
		t.Errorf("/Photos holds %q", names)
	}

	// The library survives the server forgetting what it read.
	c.server.gallery.cached = nil
	c.galleryGet("/api/gallery", &g)
	if len(g.Albums) != 1 {
		t.Errorf("after a cold read, albums = %+v", g.Albums)
	}
}

func TestGalleryNeedsTheSession(t *testing.T) {
	c := newTestClient(t)
	c.setup("correct horse battery staple", 3)
	c.cookies = nil
	for _, path := range []string{"/api/gallery", "/api/gallery/timeline"} {
		if w := c.do(http.MethodGet, path, nil, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without a session: %d", path, w.Code)
		}
	}
}

func jsonBody(t *testing.T, v any) *bytes.Reader {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(raw)
}

func TestGalleryKeepsLargerPreviewsOnlyWhenAskedTo(t *testing.T) {
	c := newTestClient(t)
	c.setup("correct horse battery staple", 3)
	c.mkdir("/Photos")
	lake := c.uploadAt("lake.jpg", "/Photos", []byte("a"), time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC))["id"].(string)
	doc := c.uploadAt("notes.txt", "/Photos", []byte("c"), time.Time{})["id"].(string)
	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"home": "/Photos"})

	big := samplePNG(t, 2400, 1200)
	put := func(id string, body []byte) int {
		return c.do(http.MethodPut, "/api/gallery/files/"+id+"/preview", bytes.NewReader(body), "image/png").Code
	}
	if code := put(lake, big); code != http.StatusConflict {
		t.Fatalf("a preview with the setting off: %d", code)
	}
	if w := c.do(http.MethodGet, "/api/gallery/files/"+lake+"/preview", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("a preview that was never stored: %d", w.Code)
	}

	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"folders": []string{"/Photos"}, "upload_root": "/Photos", "large_thumbs": true})
	if code := put(doc, big); code != http.StatusBadRequest {
		t.Errorf("a preview of a text file: %d", code)
	}
	if code := put(lake, []byte("not an image")); code != http.StatusBadRequest {
		t.Errorf("a preview that is not an image: %d", code)
	}
	if code := put(lake, big); code != http.StatusOK {
		t.Fatalf("storing a preview: %d", code)
	}

	// Stored at the size a preview is, whatever was sent.
	w := c.do(http.MethodGet, "/api/gallery/files/"+lake+"/preview", nil, "")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("GET preview: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
	if err != nil || cfg.Width != 1600 || cfg.Height != 800 {
		t.Errorf("the stored preview is %dx%d (%v), want 1600x800", cfg.Width, cfg.Height, err)
	}

	// The timeline says which pictures have one, and never shows one as a picture.
	var dec itemsBody
	c.galleryGet("/api/gallery/timeline/2026-12", &dec)
	if len(dec.Items) != 1 || dec.Items[0].ID != lake {
		t.Fatalf("December = %+v", dec.Items)
	}
	var raw struct {
		Items []map[string]any `json:"items"`
	}
	c.galleryGet("/api/gallery/timeline/2026-12", &raw)
	if raw.Items[0]["preview"] != true {
		t.Errorf("the item does not say it has a preview: %v", raw.Items[0])
	}
	var tl struct {
		Total int `json:"total"`
	}
	c.galleryGet("/api/gallery/timeline", &tl)
	if tl.Total != 1 {
		t.Errorf("total = %d: a preview is being counted as a picture", tl.Total)
	}

	// Deleting the picture through the gallery takes its preview with it.
	if w := c.do(http.MethodDelete, "/api/gallery/files/"+lake, nil, ""); w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	dir := "/Photos/.sand-gallery/previews/" + strings.ToLower(lake[:2])
	if names := c.names(dir); names != "" {
		t.Errorf("%s still holds %q", dir, names)
	}
}

func TestGalleryPageIsServedBesideTheVaults(t *testing.T) {
	c := newTestClient(t)
	if w := c.do(http.MethodGet, "/gallery", nil, ""); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/gallery/" {
		t.Errorf("GET /gallery: %d %s", w.Code, w.Header().Get("Location"))
	}
	for _, path := range []string{"/gallery/", "/gallery/albums"} {
		w := c.do(http.MethodGet, path, nil, "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<title>SAND Gallery</title>") {
			t.Errorf("GET %s: %d, and not the gallery's page", path, w.Code)
		}
		if w.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("GET %s is cached as %q", path, w.Header().Get("Cache-Control"))
		}
	}
	for _, path := range []string{"/gallery/manifest.json", "/gallery/icon-192.png"} {
		if w := c.do(http.MethodGet, path, nil, ""); w.Code != http.StatusOK {
			t.Errorf("GET %s: %d", path, w.Code)
		}
	}
	// The vault's own page is still the vault's.
	if w := c.do(http.MethodGet, "/", nil, ""); !strings.Contains(w.Body.String(), "SAND Vault") {
		t.Error("GET / is no longer the vault's page")
	}
}

func TestGallerySaysWhichFilesABackupNeedNotSend(t *testing.T) {
	c := newTestClient(t)
	c.setup("correct horse battery staple", 3)
	c.mkdir("/Photos")

	taken := time.Date(2026, 12, 19, 23, 30, 0, 0, time.UTC)
	ask := func(files ...map[string]any) (*httptest.ResponseRecorder, map[string]any) {
		return c.json(http.MethodPost, "/api/gallery/uploads/check", map[string]any{"tz": 120, "files": files})
	}
	file := func(name string, size int, at time.Time) map[string]any {
		return map[string]any{"name": name, "size": size, "mod": at.UnixMilli()}
	}
	if w, _ := ask(); w.Code != http.StatusConflict {
		t.Fatalf("asking before the gallery is set up: %d", w.Code)
	}
	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"home": "/Photos"})
	c.galleryUpload(120, map[string]time.Time{"PXL_1.jpg": taken})
	size := len("picture PXL_1.jpg")

	w, body := ask(
		file("PXL_1.jpg", size, taken),                    // held
		file("PXL_1.jpg", size+1, taken),                  // same name, another file
		file("PXL_1.jpg", size, taken.AddDate(0, 0, -30)), // held, though under another month: see below
		file("PXL_2.jpg", size, taken),                    // never sent
		map[string]any{"name": "PXL_1.jpg", "size": size}, // no date: cannot be placed
	)
	if w.Code != http.StatusOK {
		t.Fatalf("check: %d %s", w.Code, w.Body.String())
	}
	got := fmt.Sprint(body["held"])
	// The third is the same name and the very same size as a picture on the
	// timeline, dated a month away. It is that picture: another app — an
	// Immich one — files by the date a picture was taken and cuts months in
	// the server's zone, and a backup that went by the folder alone would
	// send everything such an app had stored a second time.
	if got != "[true false true false false]" {
		t.Errorf("held = %s", got)
	}
	// In UTC the picture was taken on the 19th; at +02:00 it is the 20th,
	// the same month. One a month boundary divides is asked about in the
	// zone it was uploaded in.
	edge := time.Date(2026, 11, 30, 23, 30, 0, 0, time.UTC)
	c.galleryUpload(120, map[string]time.Time{"PXL_9.jpg": edge})
	if _, body := ask(file("PXL_9.jpg", len("picture PXL_9.jpg"), edge)); fmt.Sprint(body["held"]) != "[true]" {
		t.Errorf("a picture filed across a month boundary: held = %v", body["held"])
	}
	if names := c.names("/Photos/2026/December"); !strings.Contains(names, "PXL_9.jpg") {
		t.Errorf("/Photos/2026/December holds %q", names)
	}
}

// The root is SAND Vault's to set, whether or not anything has set a gallery
// up — and an Immich app files under it, not under a folder nobody chose.
func TestThePhotoRootIsSetFromTheVault(t *testing.T) {
	i := newImmichClient(t)
	c := i.c

	var g struct {
		galleryBody
		Root string `json:"root"`
	}
	c.galleryGet("/api/gallery", &g)
	if g.Configured || g.Root != "/Photos" {
		t.Fatalf("before anything is set: %+v", g)
	}
	if w, _ := c.json(http.MethodPut, "/api/gallery/root", map[string]any{"root": " "}); w.Code != http.StatusBadRequest {
		t.Errorf("an empty root: %d", w.Code)
	}

	// No gallery yet: naming the root is what sets one up, there.
	if w, _ := c.json(http.MethodPut, "/api/gallery/root", map[string]any{"root": "/Pictures/Timeline"}); w.Code != http.StatusOK {
		t.Fatalf("setting the root: %d %s", w.Code, w.Body.String())
	}
	c.galleryGet("/api/gallery", &g)
	if !g.Configured || g.Root != "/Pictures/Timeline" || g.Home != "/Pictures/Timeline" ||
		strings.Join(g.Settings.Folders, ",") != "/Pictures/Timeline" {
		t.Fatalf("after setting the root: %+v", g)
	}

	taken := time.Date(2026, 12, 19, 16, 12, 0, 0, time.UTC)
	if _, status, code := i.upload("IMG_lake.jpg", []byte("a lake"), taken); code != http.StatusCreated {
		t.Fatalf("an Immich upload: %d %s", code, status)
	}
	if names := c.names("/Pictures/Timeline/2026/December"); names != "IMG_lake.jpg" {
		t.Errorf("/Pictures/Timeline/2026/December holds %q", names)
	}

	// Moved: uploads follow, the new folder is shown, the old one still is,
	// and the picture already stored stays where it was.
	if w, _ := c.json(http.MethodPut, "/api/gallery/root", map[string]any{"root": "/Camera"}); w.Code != http.StatusOK {
		t.Fatalf("moving the root: %d %s", w.Code, w.Body.String())
	}
	c.galleryGet("/api/gallery", &g)
	if g.Root != "/Camera" || g.Home != "/Pictures/Timeline" || g.Settings.UploadRoot != "/Camera" ||
		strings.Join(g.Settings.Folders, ",") != "/Pictures/Timeline,/Camera" {
		t.Fatalf("after moving the root: %+v", g)
	}
	if _, status, code := i.upload("IMG_hill.jpg", []byte("a hill"), taken); code != http.StatusCreated {
		t.Fatalf("an Immich upload: %d %s", code, status)
	}
	if names := c.names("/Camera/2026/December"); names != "IMG_hill.jpg" {
		t.Errorf("/Camera/2026/December holds %q", names)
	}
	if names := c.names("/Pictures/Timeline/2026/December"); names != "IMG_lake.jpg" {
		t.Errorf("/Pictures/Timeline/2026/December holds %q: setting the root moved something", names)
	}
}
