package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// immichClient is an Immich app pointed at the vault: the Immich listener's
// handler, and the token signing in gave it.
type immichClient struct {
	t       *testing.T
	c       *testClient
	handler http.Handler
	token   string
}

const immichPassword = "correct horse battery staple"

// newImmichClient makes a vault on three local "clouds", and signs an Immich
// client in to it with the vault's password.
func newImmichClient(t *testing.T) *immichClient {
	t.Helper()
	c := newTestClient(t)
	c.setup(immichPassword, 3)
	handler, err := c.server.ImmichHandler()
	if err != nil {
		t.Fatalf("ImmichHandler: %v", err)
	}
	// A picture's day is read in the machine's zone; the tests say which.
	i := &immichClient{t: t, c: c, handler: handler}
	w := i.send(http.MethodPost, "/api/auth/login", strings.NewReader(`{"email":"me@example.com","password":"`+immichPassword+`"}`), "application/json")
	if w.Code != http.StatusCreated {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	var login struct {
		AccessToken string `json:"accessToken"`
	}
	json.Unmarshal(w.Body.Bytes(), &login)
	i.token = login.AccessToken
	return i
}

func (i *immichClient) send(method, path string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	i.t.Helper()
	req := httptest.NewRequest(method, path, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if i.token != "" {
		req.Header.Set("x-immich-user-token", i.token)
	}
	w := httptest.NewRecorder()
	i.handler.ServeHTTP(w, req)
	return w
}

// get reads a JSON answer into out, failing on anything but a 200.
func (i *immichClient) get(path string, out any) {
	i.t.Helper()
	w := i.send(http.MethodGet, path, nil, "")
	if w.Code != http.StatusOK {
		i.t.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		i.t.Fatalf("GET %s: %v", path, err)
	}
}

func (i *immichClient) post(method, path, body string, out any) *httptest.ResponseRecorder {
	i.t.Helper()
	w := i.send(method, path, strings.NewReader(body), "application/json")
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			i.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
	}
	return w
}

// upload sends one file as an Immich client does, and answers with the ID it
// was given and whether it was a duplicate.
func (i *immichClient) upload(name string, content []byte, taken time.Time) (id, status string, code int) {
	i.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, _ := mw.CreateFormFile("assetData", name)
	part.Write(content)
	stamp := taken.UTC().Format("2006-01-02T15:04:05.000Z")
	mw.WriteField("fileCreatedAt", stamp)
	mw.WriteField("fileModifiedAt", stamp)
	mw.Close()
	w := i.send(http.MethodPost, "/api/assets", &buf, mw.FormDataContentType())
	var resp struct{ ID, Status string }
	json.Unmarshal(w.Body.Bytes(), &resp)
	return resp.ID, resp.Status, w.Code
}

// picture is a real JPEG of the size given, so that it can be drawn from.
func picture(t *testing.T, w, h int, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{shade, uint8(x), uint8(y), 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// sizeOf is the width and height of a JPEG.
func sizeOf(t *testing.T, data []byte) (int, int) {
	t.Helper()
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("not a JPEG: %v", err)
	}
	return cfg.Width, cfg.Height
}

type immichBuckets []struct {
	TimeBucket string `json:"timeBucket"`
	Count      int    `json:"count"`
}

type immichBucket struct {
	ID            []string  `json:"id"`
	Ratio         []float64 `json:"ratio"`
	IsImage       []bool    `json:"isImage"`
	FileCreatedAt []string  `json:"fileCreatedAt"`
}

type immichAsset struct {
	ID               string `json:"id"`
	OriginalFileName string `json:"originalFileName"`
	OriginalPath     string `json:"originalPath"`
	Width            *int   `json:"width"`
	Height           *int   `json:"height"`
}

type immichAlbum struct {
	ID         string `json:"id"`
	AlbumName  string `json:"albumName"`
	AssetCount int    `json:"assetCount"`
}

// inUTC has pictures' days read in UTC for the length of a test, whatever
// zone the machine running it is in.
func inUTC(t *testing.T) {
	t.Helper()
	was := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = was })
}

func TestImmichSignsInWithTheVaultPassword(t *testing.T) {
	i := newImmichClient(t)

	var me struct{ ID, Email string }
	i.get("/api/users/me", &me)
	if me.ID == "" {
		t.Fatalf("me: %+v", me)
	}

	stranger := &immichClient{t: t, c: i.c, handler: i.handler}
	if w := stranger.post(http.MethodPost, "/api/auth/login", `{"email":"me@example.com","password":"a guess"}`, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("a wrong password: %d", w.Code)
	}
	if w := stranger.send(http.MethodGet, "/api/timeline/buckets", nil, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", w.Code)
	}

	// It is the vault's own session: locking the vault, from SAND Vault's
	// page, ends it.
	if w, _ := i.c.json(http.MethodPost, "/api/vault/lock", nil); w.Code != http.StatusOK {
		t.Fatalf("lock: %d %s", w.Code, w.Body.String())
	}
	if w := i.send(http.MethodGet, "/api/users/me", nil, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("after the vault was locked: %d", w.Code)
	}
	// And signing in again from the app opens the vault again.
	again := &immichClient{t: t, c: i.c, handler: i.handler}
	var login struct {
		AccessToken string `json:"accessToken"`
	}
	if w := again.post(http.MethodPost, "/api/auth/login", `{"email":"x@y.z","password":"`+immichPassword+`"}`, &login); w.Code != http.StatusCreated {
		t.Fatalf("signing in to a locked vault: %d", w.Code)
	}
	again.token = login.AccessToken
	again.get("/api/users/me", &me)
}

func TestImmichTimelineIsTheVaultsPhotosFolder(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	c.mkdir("/Photos")
	c.mkdir("/Photos/Trips")
	c.mkdir("/Docs")
	lake := c.uploadAt("lake.jpg", "/Photos/Trips", picture(t, 300, 200, 10), time.Date(2026, 12, 19, 16, 12, 0, 0, time.UTC))["id"].(string)
	c.uploadAt("clip.mov", "/Photos", []byte("a film"), time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
	c.uploadAt("old.png", "/Photos", []byte("not really a png"), time.Date(2019, 7, 4, 12, 0, 0, 0, time.UTC))
	c.uploadAt("notes.txt", "/Photos", []byte("words"), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	scan := c.uploadAt("scan.jpg", "/Docs", picture(t, 100, 100, 20), time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))["id"].(string)

	var buckets immichBuckets
	i.get("/api/timeline/buckets", &buckets)
	if len(buckets) != 2 || buckets[0].TimeBucket != "2026-12-01" || buckets[0].Count != 2 || buckets[1].TimeBucket != "2019-07-01" {
		t.Fatalf("buckets: %+v", buckets)
	}
	var december immichBucket
	i.get("/api/timeline/bucket?timeBucket=2026-12-01", &december)
	if len(december.ID) != 2 || december.ID[1] != lake || december.IsImage[0] || !december.IsImage[1] {
		t.Fatalf("december: %+v", december)
	}

	var asset immichAsset
	i.get("/api/assets/"+lake, &asset)
	if asset.OriginalFileName != "lake.jpg" || asset.OriginalPath != "/Photos/Trips/lake.jpg" {
		t.Errorf("the asset: %+v", asset)
	}
	// A picture outside the photos folder is not on the timeline, though the
	// owner can still look at it by its ID: the session is the whole vault's.
	for _, id := range december.ID {
		if id == scan {
			t.Error("a picture outside the photos folder is on the timeline")
		}
	}
	if w := i.send(http.MethodGet, "/api/assets/"+scan, nil, ""); w.Code != http.StatusOK {
		t.Errorf("a picture outside the photos folder, by ID: %d", w.Code)
	}

	var stats map[string]int
	i.get("/api/assets/statistics", &stats)
	if stats["images"] != 2 || stats["videos"] != 1 || stats["total"] != 3 {
		t.Errorf("statistics: %v", stats)
	}

	// Looking is not writing: nothing has set a gallery up.
	if names := c.names("/Photos"); strings.Contains(names, ".sand-gallery") {
		t.Errorf("reading the timeline wrote to the vault: %s", names)
	}
	var g galleryBody
	c.galleryGet("/api/gallery", &g)
	if g.Configured {
		t.Error("reading the timeline set the gallery up")
	}
}

func TestImmichUploadIsFiledWhereTheGalleryFilesIt(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	taken := time.Date(2026, 12, 19, 16, 30, 0, 0, time.UTC)
	lake := picture(t, 600, 400, 30)

	id, status, code := i.upload("IMG_lake.jpg", lake, taken)
	if code != http.StatusCreated || status != "created" || id == "" {
		t.Fatalf("upload: %d %s %s", code, status, id)
	}
	if names := c.names("/Photos/2026/December"); names != "IMG_lake.jpg" {
		t.Fatalf("/Photos/2026/December holds %q", names)
	}
	// The first upload set the gallery up, as SAND Gallery would have been.
	var g galleryBody
	c.galleryGet("/api/gallery", &g)
	if !g.Configured || g.Home != "/Photos" || g.Settings.UploadRoot != "/Photos" {
		t.Errorf("the gallery after an upload: %+v", g)
	}
	// And it is on SAND Gallery's timeline, with the thumbnail the server
	// drew, since an Immich client sends none.
	var month itemsBody
	c.galleryGet("/api/gallery/timeline/2026-12", &month)
	if len(month.Items) != 1 || month.Items[0].ID != id || !month.Items[0].Thumb || !month.Items[0].Taken.Equal(taken) {
		t.Fatalf("SAND Gallery's timeline: %+v", month.Items)
	}

	// Its size was measured from the file as it arrived.
	var asset immichAsset
	i.get("/api/assets/"+id, &asset)
	if asset.Width == nil || *asset.Width != 600 || *asset.Height != 400 {
		t.Errorf("size: %v × %v", asset.Width, asset.Height)
	}
	var december immichBucket
	i.get("/api/timeline/bucket?timeBucket=2026-12-01", &december)
	if len(december.Ratio) != 1 || december.Ratio[0] != 1.5 {
		t.Errorf("ratio: %v", december.Ratio)
	}

	// The same file again is the same asset, whether it comes under the
	// same name or as the same bytes under another name and another date.
	if again, status, code := i.upload("IMG_lake.jpg", lake, taken); code != http.StatusOK || status != "duplicate" || again != id {
		t.Errorf("the same file again: %d %s %s", code, status, again)
	}
	if again, status, _ := i.upload("renamed.jpg", lake, time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)); status != "duplicate" || again != id {
		t.Errorf("the same bytes by another name: %s %s", status, again)
	}
	if names := c.names("/Photos"); strings.Contains(names, "2031") {
		t.Errorf("a duplicate was filed: %s", names)
	}
	// A different picture of the same name is a different picture.
	if other, status, _ := i.upload("IMG_lake.jpg", picture(t, 600, 400, 99), taken); status != "created" || other == id {
		t.Errorf("another picture of the same name: %s %s", status, other)
	}

	// What is not a picture or a video is not taken.
	if _, _, code := i.upload("notes.txt", []byte("words"), taken); code != http.StatusBadRequest {
		t.Errorf("a text file: %d", code)
	}
	if _, _, code := i.upload("../escape.jpg", lake, taken); code == http.StatusCreated {
		if names := c.names("/"); strings.Contains(names, "escape") {
			t.Errorf("an upload climbed out of the photos folder: %s", names)
		}
	}
}

func TestImmichDrawsThePicturesAVaultFileLacks(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	c.mkdir("/Photos")
	// Stored the way the command line stores a file: with no thumbnail.
	id := c.uploadAt("lake.jpg", "/Photos", picture(t, 3000, 2000, 40), time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC))["id"].(string)
	if w := c.do(http.MethodGet, "/api/files/"+id+"/thumb", nil, ""); w.Code != http.StatusNotFound {
		t.Fatalf("the file already has a thumbnail: %d", w.Code)
	}

	// Before it is drawn its shape is not known, and it is given a square.
	var bucket immichBucket
	i.get("/api/timeline/bucket?timeBucket=2026-12-01", &bucket)
	if bucket.Ratio[0] != 1 {
		t.Errorf("ratio before any picture of it exists: %v", bucket.Ratio[0])
	}

	w := i.send(http.MethodGet, "/api/assets/"+id+"/thumbnail?size=thumbnail", nil, "")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("thumbnail: %d %s", w.Code, w.Body.String())
	}
	if tw, th := sizeOf(t, w.Body.Bytes()); tw != 256 || th < 170 || th > 172 {
		t.Errorf("the thumbnail is %d×%d", tw, th)
	}
	// It is the vault's own thumbnail now: SAND Vault's list has it too.
	if w := c.do(http.MethodGet, "/api/files/"+id+"/thumb", nil, ""); w.Code != http.StatusOK {
		t.Errorf("the vault's thumbnail afterwards: %d", w.Code)
	}
	i.get("/api/timeline/bucket?timeBucket=2026-12-01", &bucket)
	if bucket.Ratio[0] < 1.49 || bucket.Ratio[0] > 1.51 {
		t.Errorf("ratio once drawn: %v", bucket.Ratio[0])
	}
	// Having had the whole file, the server knows its size.
	var asset immichAsset
	i.get("/api/assets/"+id, &asset)
	if asset.Width == nil || *asset.Width != 3000 || *asset.Height != 2000 {
		t.Errorf("size: %v × %v", asset.Width, asset.Height)
	}

	// The preview is the gallery's size, and is not kept unless the gallery
	// was asked for larger thumbnails.
	w = i.send(http.MethodGet, "/api/assets/"+id+"/thumbnail?size=preview", nil, "")
	if pw, ph := sizeOf(t, w.Body.Bytes()); w.Code != http.StatusOK || pw != 1600 || ph < 1066 || ph > 1067 {
		t.Errorf("the preview: %d, %d×%d", w.Code, pw, ph)
	}
	if names := c.names("/Photos"); strings.Contains(names, ".sand-gallery") {
		t.Errorf("a preview was kept unasked: %s", names)
	}
	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"home": "/Photos"})
	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"folders": []string{"/Photos"}, "upload_root": "/Photos", "large_thumbs": true})
	i.send(http.MethodGet, "/api/assets/"+id+"/thumbnail?size=preview", nil, "")
	if c.previewStatus(id) != http.StatusOK {
		t.Error("with larger thumbnails on, the preview was not kept")
	}
	// And a kept one is what is served.
	w = i.send(http.MethodGet, "/api/assets/"+id+"/thumbnail?size=preview", nil, "")
	if pw, _ := sizeOf(t, w.Body.Bytes()); pw != 1600 {
		t.Errorf("the kept preview is %d wide", pw)
	}

	// A file the server cannot draw has no picture, and says so.
	odd := c.uploadAt("broken.jpg", "/Photos", []byte("not a picture at all"), time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC))["id"].(string)
	for _, size := range []string{"thumbnail", "preview"} {
		if w := i.send(http.MethodGet, "/api/assets/"+odd+"/thumbnail?size="+size, nil, ""); w.Code != http.StatusNotFound {
			t.Errorf("a %s of a file that is not a picture: %d", size, w.Code)
		}
	}
	film := c.uploadAt("clip.mp4", "/Photos", []byte("a film"), time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC))["id"].(string)
	if w := i.send(http.MethodGet, "/api/assets/"+film+"/thumbnail", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("a thumbnail of a video: %d", w.Code)
	}
}

func TestImmichServesTheFileItselfInRanges(t *testing.T) {
	i := newImmichClient(t)
	c := i.c
	c.mkdir("/Photos")
	id := c.uploadAt("clip.mp4", "/Photos", []byte("0123456789"), time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC))["id"].(string)

	if w := i.send(http.MethodGet, "/api/assets/"+id+"/original", nil, ""); w.Code != http.StatusOK || w.Body.String() != "0123456789" {
		t.Errorf("the original: %d %q", w.Code, w.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet, "/api/assets/"+id+"/video/playback", nil)
	req.Header.Set("x-immich-user-token", i.token)
	req.Header.Set("Range", "bytes=3-6")
	w := httptest.NewRecorder()
	i.handler.ServeHTTP(w, req)
	if w.Code != http.StatusPartialContent || w.Body.String() != "3456" {
		t.Errorf("a range of the video: %d %q", w.Code, w.Body.String())
	}

	// A file that is not a picture or a video is not served, by any ID.
	c.mkdir("/Docs")
	doc := c.uploadAt("taxes.pdf", "/Docs", []byte("%PDF"), time.Time{})["id"].(string)
	for _, path := range []string{"", "/original", "/thumbnail"} {
		if w := i.send(http.MethodGet, "/api/assets/"+doc+path, nil, ""); w.Code == http.StatusOK {
			t.Errorf("GET /assets/{a document}%s: %d", path, w.Code)
		}
	}
}

func TestImmichAlbumsAreTheGallerysAlbums(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	lake, _, _ := i.upload("lake.jpg", picture(t, 30, 20, 1), time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC))
	hill, _, _ := i.upload("hill.jpg", picture(t, 30, 20, 2), time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC))

	// Immich's page makes an album before it has a name for it.
	var first, second, named immichAlbum
	if w := i.post(http.MethodPost, "/api/albums", `{"albumName":"","assetIds":["`+lake+`"]}`, &first); w.Code != http.StatusCreated {
		t.Fatalf("an album: %d %s", w.Code, w.Body.String())
	}
	i.post(http.MethodPost, "/api/albums", `{"albumName":""}`, &second)
	if first.AlbumName != "Untitled" || second.AlbumName != "Untitled (2)" || first.AssetCount != 1 {
		t.Fatalf("albums made with no name: %+v %+v", first, second)
	}
	if w := i.post(http.MethodPatch, "/api/albums/"+first.ID, `{"albumName":"Tahoe 2026"}`, &named); w.Code != http.StatusOK || named.AlbumName != "Tahoe 2026" {
		t.Fatalf("renaming: %d %+v", w.Code, named)
	}
	if w := i.post(http.MethodPatch, "/api/albums/"+second.ID, `{"albumName":"tahoe 2026"}`, nil); w.Code != http.StatusBadRequest {
		t.Errorf("a name another album has: %d", w.Code)
	}

	// SAND Gallery sees the same albums, by its own IDs.
	var g galleryBody
	c.galleryGet("/api/gallery", &g)
	names := map[string]int{}
	var tahoe string
	for _, a := range g.Albums {
		names[a.Name] = a.Count
		if a.Name == "Tahoe 2026" {
			tahoe = a.ID
		}
	}
	if len(names) != 2 || names["Tahoe 2026"] != 1 || tahoe == "" {
		t.Fatalf("SAND Gallery's albums: %+v", g.Albums)
	}

	// And one made in SAND Gallery is an Immich album, under an ID that
	// stays the same.
	if w, _ := c.json(http.MethodPost, "/api/gallery/albums", map[string]any{"name": "Family", "items": []string{hill}}); w.Code != http.StatusCreated {
		t.Fatalf("an album in SAND Gallery: %d %s", w.Code, w.Body.String())
	}
	find := func(name string) immichAlbum {
		var albums []immichAlbum
		i.get("/api/albums", &albums)
		for _, a := range albums {
			if a.AlbumName == name {
				return a
			}
		}
		t.Fatalf("no album called %s among %+v", name, albums)
		return immichAlbum{}
	}
	family := find("Family")
	if family.AssetCount != 1 || family.ID != find("Family").ID || len(family.ID) != 36 {
		t.Errorf("the gallery's album in Immich: %+v", family)
	}

	// Adding: one that is new, one already in, one that is not a picture.
	var added []struct {
		ID      string `json:"id"`
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	i.post(http.MethodPut, "/api/albums/"+family.ID+"/assets", `{"ids":["`+lake+`","`+hill+`","nothing"]}`, &added)
	if len(added) != 3 || !added[0].Success || added[1].Error != "duplicate" || added[2].Success {
		t.Errorf("adding: %+v", added)
	}
	var buckets immichBuckets
	i.get("/api/timeline/buckets?albumId="+family.ID, &buckets)
	if len(buckets) != 1 || buckets[0].Count != 2 {
		t.Errorf("the album's timeline: %+v", buckets)
	}
	var of []immichAlbum
	i.get("/api/albums?assetId="+lake, &of)
	if len(of) != 2 {
		t.Errorf("the albums the lake is in: %+v", of)
	}

	i.post(http.MethodDelete, "/api/albums/"+family.ID+"/assets", `{"ids":["`+hill+`"]}`, &added)
	if len(added) != 1 || !added[0].Success || find("Family").AssetCount != 1 {
		t.Errorf("removing: %+v", added)
	}
	if w := i.send(http.MethodDelete, "/api/albums/"+family.ID, nil, ""); w.Code != http.StatusNoContent {
		t.Errorf("deleting the album: %d", w.Code)
	}
	// An album is a list: deleting one deletes no picture.
	if names := c.names("/Photos/2026/December"); names != "hill.jpg lake.jpg" {
		t.Errorf("after deleting an album the folder holds %q", names)
	}
	if w := i.send(http.MethodGet, "/api/albums/"+family.ID, nil, ""); w.Code != http.StatusBadRequest {
		t.Errorf("the deleted album: %d", w.Code)
	}
}

func TestImmichDeleteErasesFromTheVault(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	taken := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	lake, _, _ := i.upload("lake.jpg", picture(t, 30, 20, 1), taken)
	hill, _, _ := i.upload("hill.jpg", picture(t, 30, 20, 2), taken)
	c.mkdir("/Docs")
	doc := c.uploadAt("taxes.pdf", "/Docs", []byte("%PDF"), time.Time{})["id"].(string)

	// An ID is not a way to erase what is not a picture.
	if w := i.post(http.MethodDelete, "/api/assets", `{"ids":["`+lake+`","`+doc+`","nothing"]}`, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	// It is one of the vault's own delete runs, and is followed like one.
	runs := c.pollEraseRuns(t)
	if len(runs) != 1 {
		t.Fatalf("delete runs: %v", runs)
	}
	if names := c.names("/Photos/2026/December"); names != "hill.jpg" {
		t.Errorf("after the delete /Photos/2026/December holds %q", names)
	}
	if names := c.names("/Docs"); names != "taxes.pdf" {
		t.Errorf("after the delete /Docs holds %q", names)
	}
	var buckets immichBuckets
	i.get("/api/timeline/buckets", &buckets)
	if len(buckets) != 1 || buckets[0].Count != 1 {
		t.Errorf("the timeline afterwards: %+v", buckets)
	}
	if w := i.send(http.MethodGet, "/api/assets/"+lake, nil, ""); w.Code != http.StatusBadRequest {
		t.Errorf("the deleted asset: %d", w.Code)
	}
	_ = hill
}

func TestImmichSearchReadsNamesAndFolders(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	c.mkdir("/Photos")
	c.mkdir("/Photos/Trips")
	lake := c.uploadAt("IMG_Lake.jpg", "/Photos/Trips", []byte("a"), time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC))["id"].(string)
	c.uploadAt("hill.jpg", "/Photos", []byte("b"), time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC))

	var found struct {
		Assets struct {
			Items []immichAsset `json:"items"`
		} `json:"assets"`
	}
	for _, body := range []string{`{"query":"lake"}`, `{"originalFileName":"IMG_"}`, `{"originalPath":"/photos/trips"}`} {
		i.post(http.MethodPost, "/api/search/metadata", body, &found)
		if len(found.Assets.Items) != 1 || found.Assets.Items[0].ID != lake {
			t.Errorf("search %s: %+v", body, found.Assets.Items)
		}
	}
	i.post(http.MethodPost, "/api/search/metadata", `{"query":"jpg"}`, &found)
	if len(found.Assets.Items) != 2 || found.Assets.Items[0].ID != lake {
		t.Errorf("newest first: %+v", found.Assets.Items)
	}
}

func TestImmichWebFolderMustHoldTheWebClient(t *testing.T) {
	s := &Server{ImmichWeb: t.TempDir()}
	c := newTestClientOf(t, s)
	c.setup(immichPassword, 3)
	if _, err := s.ImmichHandler(); err == nil || !strings.Contains(err.Error(), "index.html") {
		t.Errorf("a folder with no index.html in it: %v", err)
	}
}

// restrict marks a file or a folder restricted, setting a password for
// restricted files first if there is none.
func (i *immichClient) restrict(path string) {
	i.t.Helper()
	c := i.c
	if _, status := c.json(http.MethodGet, "/api/restricted", nil); status["configured"] != true {
		if w, body := c.json(http.MethodPost, "/api/restricted/password", map[string]any{"password": apiRestrictedPassword}); w.Code != http.StatusOK {
			i.t.Fatalf("set password: %d %v", w.Code, body)
		}
	}
	if w, body := c.json(http.MethodPost, "/api/restricted/mark", map[string]any{"path": path, "restricted": true}); w.Code != http.StatusOK {
		i.t.Fatalf("mark %s: %d %v", path, w.Code, body)
	}
}

// A restricted file is, to an Immich client that has not given the PIN, a
// name and a date in its locked folder and nothing more, and opening
// restricted files in SAND Vault does not change that. What a session that
// has given it is shown is in immich_locked_test.go.
func TestImmichShowsNothingOfRestrictedFilesButThatTheyAreLocked(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	day := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	lakeBytes, noteBytes := picture(t, 30, 20, 1), picture(t, 30, 20, 2)
	lake, _, _ := i.upload("lake.jpg", lakeBytes, day)
	note, _, _ := i.upload("note.jpg", noteBytes, day)
	// A second folder on the timeline, restricted as a folder.
	c.mkdir("/Photos/private")
	inFolder, _ := c.uploadInto("", "safe.jpg", "/Photos/private", picture(t, 30, 20, 3))["id"].(string)
	if lake == "" || note == "" || inFolder == "" {
		t.Fatalf("uploads: %q %q %q", lake, note, inFolder)
	}

	var album immichAlbum
	if w := i.post(http.MethodPost, "/api/albums", `{"albumName":"Trip","assetIds":["`+lake+`","`+note+`"]}`, &album); w.Code != http.StatusCreated || album.AssetCount != 2 {
		t.Fatalf("an album: %d %+v", w.Code, album)
	}

	i.restrict("/Photos/2026/December/note.jpg")
	i.restrict("/Photos/private")

	check := func(when string) {
		t.Helper()
		// The phone's copy has all three, and knows which two are locked.
		synced := i.synced()
		for id, want := range map[string]string{lake: "timeline", note: "locked", inFolder: "locked"} {
			if synced[id] == nil || synced[id]["visibility"] != want {
				t.Errorf("%s: the sync feed has %v for a picture that is %s", when, synced[id], want)
			}
		}
		if len(synced) != 3 {
			t.Errorf("%s: the sync feed holds %d assets, want 3", when, len(synced))
		}
		if w := i.send(http.MethodGet, "/api/timeline/buckets?visibility=locked", nil, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: the locked folder, not unlocked: %d", when, w.Code)
		}
		var found struct {
			Assets struct{ Count int }
		}
		i.post(http.MethodPost, "/api/search/metadata", `{"originalFileName":".jpg"}`, &found)
		if found.Assets.Count != 1 {
			t.Errorf("%s: a search finds %d, want 1", when, found.Assets.Count)
		}
		var buckets immichBuckets
		i.get("/api/timeline/buckets", &buckets)
		total := 0
		for _, b := range buckets {
			total += b.Count
		}
		if total != 1 {
			t.Errorf("%s: the timeline counts %d, want 1", when, total)
		}
		var got immichAlbum
		i.get("/api/albums/"+album.ID, &got)
		if got.AssetCount != 1 {
			t.Errorf("%s: the album counts %d, want 1", when, got.AssetCount)
		}
		var of []immichAlbum
		i.get("/api/albums?assetId="+note, &of)
		if len(of) != 0 {
			t.Errorf("%s: a restricted file is said to be in %d albums", when, len(of))
		}
		for _, id := range []string{note, inFolder} {
			for _, path := range []string{"/api/assets/" + id, "/api/assets/" + id + "/original", "/api/assets/" + id + "/thumbnail", "/api/assets/" + id + "/thumbnail?size=preview"} {
				if w := i.send(http.MethodGet, path, nil, ""); w.Code != http.StatusNotFound && w.Code != http.StatusBadRequest {
					t.Errorf("%s: GET %s: %d, want it not found", when, path, w.Code)
				}
			}
		}
		if w := i.send(http.MethodGet, "/api/assets/"+lake+"/original", nil, ""); w.Code != http.StatusOK {
			t.Errorf("%s: the unrestricted file: %d", when, w.Code)
		}
	}
	check("closed")
	if w, body := c.json(http.MethodPost, "/api/restricted/open", map[string]any{"password": apiRestrictedPassword, "minutes": 5}); w.Code != http.StatusOK {
		t.Fatalf("open: %d %v", w.Code, body)
	}
	check("open")

	// Nor can one be changed by naming it: not put in an album, taken out of
	// one, or erased.
	var added []struct {
		ID      string
		Success bool
	}
	i.post(http.MethodPut, "/api/albums/"+album.ID+"/assets", `{"ids":["`+inFolder+`"]}`, &added)
	if len(added) != 1 || added[0].Success {
		t.Errorf("adding a restricted file to an album: %+v", added)
	}
	i.post(http.MethodDelete, "/api/albums/"+album.ID+"/assets", `{"ids":["`+note+`"]}`, nil)
	i.post(http.MethodDelete, "/api/assets", `{"ids":["`+note+`","`+inFolder+`"],"force":true}`, nil)
	if names := c.listNames(t, "", "/Photos/2026/December"); len(names) != 2 {
		t.Errorf("after a delete of a restricted file by ID, /Photos/2026/December holds %v", names)
	}
	if names := c.listNames(t, "", "/Photos/private"); len(names) != 1 {
		t.Errorf("after a delete of a restricted file by ID, /Photos/private holds %v", names)
	}
	var g galleryBody
	c.galleryGet("/api/gallery", &g)
	if len(g.Albums) != 1 || g.Albums[0].Count != 2 {
		t.Errorf("SAND Gallery's album after Immich tried to take a restricted file out: %+v", g.Albums)
	}

	// A phone holding the same bytes is told they are stored, rather than
	// given a second, unrestricted copy of them.
	if held := i.held(noteBytes); held != note {
		t.Errorf("the upload check for a restricted file's bytes: %q, want %q", held, note)
	}
	if id, status, _ := i.upload("again.jpg", noteBytes, day); id != note || status != "duplicate" {
		t.Errorf("sending a restricted file's bytes again: %q %q", id, status)
	}
}
