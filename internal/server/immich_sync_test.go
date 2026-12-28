package server

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sha1Hex(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

func sha1Base64(data []byte) string {
	sum := sha1.Sum(data)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// held asks, as an Immich client does before it uploads, whether the server
// has a file with these bytes, and answers with the asset's ID or "".
func (i *immichClient) held(content []byte) string {
	i.t.Helper()
	var resp struct {
		Results []struct{ Action, AssetID string }
	}
	w := i.post(http.MethodPost, "/api/assets/bulk-upload-check",
		`{"assets":[{"id":"x","checksum":"`+sha1Hex(content)+`"}]}`, &resp)
	if w.Code != http.StatusOK || len(resp.Results) != 1 {
		i.t.Fatalf("upload check: %d %s", w.Code, w.Body.String())
	}
	if resp.Results[0].Action == "accept" {
		return ""
	}
	return resp.Results[0].AssetID
}

// synced is what a phone signing in afresh would be sent: the assets, by
// ID, as the sync feed describes them.
func (i *immichClient) synced() map[string]map[string]any {
	i.t.Helper()
	w := i.send(http.MethodPost, "/api/sync/stream", strings.NewReader(
		`{"types":["AuthUsersV2","UsersV1","AssetsV2","AssetExifsV1","AlbumsV3","AlbumUsersV1","AlbumToAssetsV1"],"reset":true}`), "application/json")
	if w.Code != http.StatusOK {
		i.t.Fatalf("sync: %d %s", w.Code, w.Body.String())
	}
	out := map[string]map[string]any{}
	complete := false
	lines := bufio.NewScanner(w.Body)
	for lines.Scan() {
		var line struct {
			Type string
			Data map[string]any
		}
		if err := json.Unmarshal(lines.Bytes(), &line); err != nil {
			i.t.Fatalf("not a sync line: %s", lines.Text())
		}
		if line.Type == "AssetV2" {
			out[line.Data["id"].(string)] = line.Data
		}
		complete = line.Type == "SyncCompleteV1"
	}
	if !complete {
		i.t.Fatalf("the sync did not finish: %s", w.Body.String())
	}
	return out
}

// galleryHolds asks, as SAND Gallery's phone backup does, whether a file of
// this name, size and date need not be sent.
func (c *testClient) galleryHolds(tz int, name string, size int, mod time.Time) bool {
	c.t.Helper()
	w, body := c.json(http.MethodPost, "/api/gallery/uploads/check", map[string]any{
		"tz": tz, "files": []map[string]any{{"name": name, "size": size, "mod": mod.UnixMilli()}},
	})
	if w.Code != http.StatusOK {
		c.t.Fatalf("gallery check: %d %s", w.Code, w.Body.String())
	}
	return fmt.Sprint(body["held"]) == "[true]"
}

// A phone with both apps on it, backing the same camera roll up through
// each: whichever gets to a picture first, the other does not store it
// again — and, where it can be known without the bytes, does not send it.
func TestSandGalleryAndImmichDoNotStoreAPictureTwice(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	c.mkdir("/Photos")
	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"home": "/Photos"})

	// SAND Gallery first. Its upload is the vault's own upload, and the
	// server takes the SHA-1 as the file goes by.
	taken := time.Date(2026, 12, 19, 16, 30, 0, 0, time.UTC)
	stored := c.galleryUpload(120, map[string]time.Time{"PXL_1.jpg": taken})
	id := stored[0]["file"].(map[string]any)["id"].(string)
	bytesOf := []byte("picture PXL_1.jpg")

	// So an Immich client that asks first is told not to send it,
	if got := i.held(bytesOf); got != id {
		t.Errorf("Immich's upload check for a picture SAND Gallery stored: %q, want %q", got, id)
	}
	// a phone is given the checksum it will compare its own files against,
	if got := i.synced()[id]["checksum"]; got != sha1Base64(bytesOf) {
		t.Errorf("the checksum a phone is sent: %v, want %s", got, sha1Base64(bytesOf))
	}
	// and one that sends it all the same — under the name and the date it
	// knows the picture by — stores nothing.
	again, status, _ := i.upload("IMG_20261219.jpg", bytesOf, taken.AddDate(0, -2, 0))
	if status != "duplicate" || again != id {
		t.Errorf("Immich sending what SAND Gallery stored: %s %s", status, again)
	}

	// Immich first. Half past eleven at night on the 30th of November in
	// UTC, where the server is — and half past one on the 1st of December
	// on a phone two hours east, which is where SAND Gallery would file it.
	edge := time.Date(2026, 11, 30, 23, 30, 0, 0, time.UTC)
	lake := picture(t, 40, 30, 7)
	lakeID, status, _ := i.upload("IMG_lake.jpg", lake, edge)
	if status != "created" {
		t.Fatalf("Immich's upload: %s", status)
	}
	if names := c.names("/Photos/2026/November"); names != "IMG_lake.jpg" {
		t.Fatalf("/Photos/2026/November holds %q", names)
	}
	// SAND Gallery's backup asks by name, size and date, and is told it is
	// held: by its own reckoning of the month, and by a date that is not
	// the one Immich was given at all.
	if !c.galleryHolds(120, "IMG_lake.jpg", len(lake), edge) {
		t.Error("SAND Gallery would send a picture Immich stored, for the sake of a time zone")
	}
	if !c.galleryHolds(120, "IMG_lake.jpg", len(lake), edge.AddDate(0, 3, 0)) {
		t.Error("SAND Gallery would send a picture Immich stored, for the sake of a date")
	}
	// A file that only shares the name is still sent.
	if c.galleryHolds(120, "IMG_lake.jpg", len(lake)+1, edge) {
		t.Error("a different file of the same name was taken for the picture")
	}
	if got := i.held(lake); got != lakeID {
		t.Errorf("Immich's upload check for a picture Immich stored: %q", got)
	}

	// Two pictures, each stored once.
	if assets := i.synced(); len(assets) != 2 {
		t.Errorf("the library holds %d pictures, want 2", len(assets))
	}
}

// What the server learns of a picture's SHA-1 is kept in the vault, in small
// batches that are folded together, and is there for a server started later.
func TestImmichChecksumsAreKeptInTheVault(t *testing.T) {
	i := newImmichClient(t)
	c := i.c
	c.mkdir("/Photos")
	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"home": "/Photos"})
	v, _ := c.server.Vault()
	ctx := context.Background()
	digest := func(n int) (string, string) {
		return fmt.Sprintf("%064x", n), fmt.Sprintf("%040x", n)
	}

	book := &c.server.immichSums
	book.load(ctx, v, "/Photos")
	never := func() { t.Error("a batch was written by the clock during the test") }
	for n := 1; n <= sumsFold+3; n++ {
		sha256, sum := digest(n)
		book.note(sha256, sum, never)
		book.flush(ctx, v)
	}
	// Recorded twice is recorded once, and nonsense is not recorded.
	sha256, sum := digest(1)
	book.note(sha256, sum, never)
	book.note("short", "shorter", never)
	book.flush(ctx, v)

	names := strings.Fields(c.names("/Photos/.sand-gallery/immich"))
	if len(names) == 0 || len(names) > sumsFold {
		t.Errorf("%d batches are kept: they were not folded", len(names))
	}
	// A server that starts now reads them all back.
	var later sumBook
	later.load(ctx, v, "/Photos")
	for n := 1; n <= sumsFold+3; n++ {
		sha256, sum := digest(n)
		if got := later.get(strings.ToUpper(sha256)); got != sum {
			t.Fatalf("checksum %d read back as %q", n, got)
		}
	}
	if later.get(fmt.Sprintf("%064x", 999)) != "" || !later.lacking(fmt.Sprintf("%064x", 999)) {
		t.Error("a checksum nobody recorded was read back")
	}
	if got := later.reverse([]string{fmt.Sprintf("%040X", 2), "unknown"}); len(got) != 1 || got[fmt.Sprintf("%064x", 2)] == "" {
		t.Errorf("read the other way: %v", got)
	}
	// They are the gallery's own business, and not on anybody's timeline.
	if assets := i.synced(); len(assets) != 0 {
		t.Errorf("the checksums are on the timeline: %v", assets)
	}
}

// With --immich-backfill, the SHA-1 of a picture that was stored before
// Immich was ever served is read from the vault in the background.
func TestImmichBackfillLearnsChecksumsOfWhatWasAlreadyStored(t *testing.T) {
	s := &Server{ImmichBackfill: true}
	c := newTestClientOf(t, s)
	c.setup(immichPassword, 3)
	c.mkdir("/Photos")
	lake := picture(t, 40, 30, 3)
	id := c.uploadAt("lake.jpg", "/Photos", lake, time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC))["id"].(string)

	handler, err := s.ImmichHandler()
	if err != nil {
		t.Fatal(err)
	}
	i := &immichClient{t: t, c: c, handler: handler}
	var login struct{ AccessToken string }
	i.post(http.MethodPost, "/api/auth/login", `{"email":"a@b.c","password":"`+immichPassword+`"}`, &login)
	i.token = login.AccessToken

	if got := i.held(lake); got != "" {
		t.Fatalf("the checksum was known before anything had read the file: %s", got)
	}
	// A sync is what sets it going.
	i.synced()
	deadline := time.Now().Add(20 * time.Second)
	for i.held(lake) != id {
		if time.Now().After(deadline) {
			t.Fatal("the picture's checksum was never learned")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := i.synced()[id]["checksum"]; got != sha1Base64(lake) {
		t.Errorf("the checksum a phone is sent afterwards: %v", got)
	}
}

func TestImmichDrawsAVideoFromAFrameOfIt(t *testing.T) {
	tool, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	path := filepath.Join(t.TempDir(), "clip.mp4")
	if out, err := exec.Command(tool, "-nostdin", "-loglevel", "error", "-f", "lavfi",
		"-i", "testsrc=duration=3:size=320x180:rate=10", "-pix_fmt", "yuv420p", path).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg could not make a test video: %v: %s", err, out)
	}
	clip, _ := os.ReadFile(path)

	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	taken := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)

	// Sent through Immich, its thumbnail is drawn as it arrives,
	id, status, _ := i.upload("clip.mp4", clip, taken)
	if status != "created" {
		t.Fatalf("upload: %s", status)
	}
	if w := c.do(http.MethodGet, "/api/files/"+id+"/thumb", nil, ""); w.Code != http.StatusOK {
		t.Fatalf("the vault has no thumbnail of an uploaded video: %d", w.Code)
	}
	w := i.send(http.MethodGet, "/api/assets/"+id+"/thumbnail?size=thumbnail", nil, "")
	if tw, th := sizeOf(t, w.Body.Bytes()); w.Code != http.StatusOK || tw != 256 || th != 144 {
		t.Errorf("the thumbnail: %d, %d×%d", w.Code, tw, th)
	}
	// and its size and length are known, to the page and to a phone.
	var asset struct {
		Width, Height, Duration *int
	}
	i.get("/api/assets/"+id, &asset)
	if asset.Width == nil || *asset.Width != 320 || *asset.Height != 180 || asset.Duration == nil || *asset.Duration != 3000 {
		t.Errorf("the video: %v × %v, %v ms", deref(asset.Width), deref(asset.Height), deref(asset.Duration))
	}
	if got := i.synced()[id]["duration"]; got != float64(3000) {
		t.Errorf("the length a phone is sent: %v", got)
	}

	// One stored some other way, with no thumbnail, is drawn when it is
	// first looked at — from a few ranges of it, read out of the vault.
	c.mkdir("/Photos/Films")
	other := c.uploadAt("holiday.mp4", "/Photos/Films", append(clip, 0), taken)["id"].(string)
	for _, size := range []string{"thumbnail", "preview"} {
		w := i.send(http.MethodGet, "/api/assets/"+other+"/thumbnail?size="+size, nil, "")
		if w.Code != http.StatusOK {
			t.Fatalf("a %s of a stored video: %d %s", size, w.Code, w.Body.String())
		}
		if pw, ph := sizeOf(t, w.Body.Bytes()); pw*9 != ph*16 {
			t.Errorf("the %s is %d×%d", size, pw, ph)
		}
	}
	if w := c.do(http.MethodGet, "/api/files/"+other+"/thumb", nil, ""); w.Code != http.StatusOK {
		t.Errorf("the drawn thumbnail was not kept: %d", w.Code)
	}
}

// A picture of a kind the server cannot decode itself is drawn by ffmpeg,
// as a film one frame long.
func TestImmichDrawsPicturesOfOtherKindsWithFfmpeg(t *testing.T) {
	tool, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	c.mkdir("/Photos")
	at := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	drawn := 0
	for _, name := range []string{"shot.webp", "scan.tiff", "icon.bmp"} {
		path := filepath.Join(t.TempDir(), name)
		if out, err := exec.Command(tool, "-nostdin", "-loglevel", "error", "-f", "lavfi",
			"-i", "testsrc=size=320x180", "-frames:v", "1", path).CombinedOutput(); err != nil {
			t.Logf("ffmpeg here cannot write %s: %v: %s", name, err, out)
			continue
		}
		data, _ := os.ReadFile(path)
		id := c.uploadAt(name, "/Photos", data, at)["id"].(string)
		w := i.send(http.MethodGet, "/api/assets/"+id+"/thumbnail?size=thumbnail", nil, "")
		if w.Code != http.StatusOK {
			t.Errorf("a thumbnail of %s: %d %s", name, w.Code, w.Body.String())
			continue
		}
		if tw, th := sizeOf(t, w.Body.Bytes()); tw != 256 || th != 144 {
			t.Errorf("the thumbnail of %s is %d×%d", name, tw, th)
		}
		drawn++
	}
	if drawn == 0 {
		t.Skip("ffmpeg here writes none of the kinds tried")
	}

	// What cannot be drawn at all is still a plain 404, said once in the log.
	id := c.uploadAt("broken.webp", "/Photos", []byte("not a picture"), at)["id"].(string)
	if w := i.send(http.MethodGet, "/api/assets/"+id+"/thumbnail", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("a thumbnail of nonsense: %d", w.Code)
	}
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestImmichFoldersAndArchivesReadTheVault(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	c.mkdir("/Photos")
	c.mkdir("/Photos/Trips")
	at := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	lake := c.uploadAt("lake.jpg", "/Photos/Trips", []byte("the lake"), at)["id"].(string)
	hill := c.uploadAt("hill.jpg", "/Photos", []byte("the hill"), at)["id"].(string)
	c.uploadAt("notes.txt", "/Photos", []byte("words"), at)

	var folders []string
	i.get("/api/view/folder/unique-paths", &folders)
	if strings.Join(folders, " ") != "/Photos /Photos/Trips" {
		t.Errorf("folders: %v", folders)
	}
	var in []immichAsset
	i.get("/api/view/folder?path=/Photos/Trips", &in)
	if len(in) != 1 || in[0].ID != lake {
		t.Errorf("/Photos/Trips: %+v", in)
	}

	w := i.post(http.MethodPost, "/api/download/archive", `{"assetIds":["`+lake+`","`+hill+`"]}`, nil)
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatalf("the archive: %d: %v", w.Code, err)
	}
	got := map[string]string{}
	for _, f := range archive.File {
		src, _ := f.Open()
		data, _ := io.ReadAll(src)
		got[f.Name] = string(data)
	}
	if len(got) != 2 || got["lake.jpg"] != "the lake" || got["hill.jpg"] != "the hill" {
		t.Errorf("the archive holds %v", got)
	}
}
