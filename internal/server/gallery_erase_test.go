package server

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// galleryWithPreviews sets a gallery up on /Photos holding the pictures
// named, each with a stored preview, and returns their IDs by name.
func galleryWithPreviews(t *testing.T, c *testClient, names ...string) map[string]string {
	t.Helper()
	c.setup("correct horse battery staple", 3)
	c.mkdir("/Photos")
	ids := map[string]string{}
	for i, name := range names {
		ids[name] = c.uploadAt(name, "/Photos", []byte(name), time.Date(2026, 12, 1+i, 0, 0, 0, 0, time.UTC))["id"].(string)
	}
	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{"home": "/Photos"})
	c.json(http.MethodPut, "/api/gallery/settings", map[string]any{
		"folders": []string{"/Photos"}, "upload_root": "/Photos", "large_thumbs": true,
	})
	big := samplePNG(t, 2400, 1200)
	for name, id := range ids {
		if w := c.do(http.MethodPut, "/api/gallery/files/"+id+"/preview", bytes.NewReader(big), "image/png"); w.Code != http.StatusOK {
			t.Fatalf("storing a preview of %s: %d %s", name, w.Code, w.Body.String())
		}
	}
	return ids
}

func (c *testClient) previewStatus(id string) int {
	return c.do(http.MethodGet, "/api/gallery/files/"+id+"/preview", nil, "").Code
}

// A selection deleted from the gallery is one detached run: answered at once,
// counted in pictures, and taking the previews of what it erased with it.
func TestGalleryDeletesASelectionAsOneRun(t *testing.T) {
	c := newTestClient(t)
	ids := galleryWithPreviews(t, c, "lake.jpg", "hill.jpg", "kept.jpg")

	w, body := c.json(http.MethodPost, "/api/gallery/delete", map[string]any{
		"ids": []string{ids["lake.jpg"], ids["hill.jpg"], ids["lake.jpg"], "no-such-file"},
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	run, _ := body["run"].(map[string]any)
	if run == nil || run["id"] == "" {
		t.Fatalf("no run in the answer: %v", body)
	}
	if detached, _ := run["detached"].(bool); !detached {
		t.Errorf("the run is not detached: %v", run)
	}
	// Two pictures to go: the previews are not part of the count.
	if at, _ := run["at"].(map[string]any); at == nil || at["total"] != float64(2) {
		t.Errorf("at = %v, want total 2", run["at"])
	}

	runs := c.pollEraseRuns(t)
	if len(runs) != 1 || runs[0]["id"] != run["id"] {
		t.Fatalf("runs = %v, want the one started", runs)
	}
	report, _ := runs[0]["report"].(map[string]any)
	if report == nil || report["deleted"] != float64(2) || runs[0]["error"] != nil {
		t.Errorf("run = %v, want 2 deleted and no error", runs[0])
	}
	if missing, _ := report["missing"].([]any); len(missing) != 1 || missing[0] != "no-such-file" {
		t.Errorf("missing = %v, want the one ID that named nothing", report["missing"])
	}

	if names := c.names("/Photos"); strings.Contains(names, "lake.jpg") || strings.Contains(names, "hill.jpg") || !strings.Contains(names, "kept.jpg") {
		t.Errorf("/Photos holds %q", names)
	}
	for _, gone := range []string{"lake.jpg", "hill.jpg"} {
		if code := c.previewStatus(ids[gone]); code == http.StatusOK {
			t.Errorf("the preview of %s outlived it", gone)
		}
	}
	if code := c.previewStatus(ids["kept.jpg"]); code != http.StatusOK {
		t.Errorf("the preview of a picture that was not deleted: %d", code)
	}
}

// One picture is the same request, labelled by where it lived.
func TestGalleryDeletesOnePictureByTheSameRoad(t *testing.T) {
	c := newTestClient(t)
	ids := galleryWithPreviews(t, c, "lake.jpg")

	w, body := c.json(http.MethodPost, "/api/gallery/delete", map[string]any{"ids": []string{ids["lake.jpg"]}})
	if w.Code != http.StatusAccepted {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if run, _ := body["run"].(map[string]any); run["label"] != "/Photos/lake.jpg" {
		t.Errorf("label = %v", run["label"])
	}
	c.pollEraseRuns(t)
	if names := c.names("/Photos"); strings.Contains(names, "lake.jpg") {
		t.Errorf("/Photos still holds %q", names)
	}
}

// Deleting what is already gone is an answer, not an error and not a run;
// naming nothing at all is a bad request.
func TestGalleryDeleteOfNothing(t *testing.T) {
	c := newTestClient(t)
	ids := galleryWithPreviews(t, c, "lake.jpg")
	c.json(http.MethodPost, "/api/gallery/delete", map[string]any{"ids": []string{ids["lake.jpg"]}})
	c.pollEraseRuns(t)

	w, body := c.json(http.MethodPost, "/api/gallery/delete", map[string]any{"ids": []string{ids["lake.jpg"]}})
	if w.Code != http.StatusOK || body["run"] != nil || body["deleted"] != float64(0) {
		t.Errorf("a second delete: %d %v", w.Code, body)
	}
	if w, _ := c.json(http.MethodPost, "/api/gallery/delete", map[string]any{"ids": []string{" "}}); w.Code != http.StatusBadRequest {
		t.Errorf("a delete naming nothing: %d", w.Code)
	}
}

// The sweep takes only the previews whose pictures are gone, so a delete
// stopped part-way keeps the previews of what it never reached.
func TestSweepPreviewsLeavesThoseOfPicturesStillThere(t *testing.T) {
	c := newTestClient(t)
	ids := galleryWithPreviews(t, c, "lake.jpg", "hill.jpg")
	v, _ := c.server.Vault()

	pairs := previewsOf(v, "", "/Photos", []string{ids["lake.jpg"], ids["hill.jpg"], "no-such-file"})
	if len(pairs) != 2 {
		t.Fatalf("pairs = %v, want one per picture with a preview", pairs)
	}
	if _, err := v.Delete(context.Background(), ids["lake.jpg"]); err != nil {
		t.Fatal(err)
	}
	sweepPreviews(context.Background(), v, pairs)

	if code := c.previewStatus(ids["hill.jpg"]); code != http.StatusOK {
		t.Errorf("the preview of a picture still there: %d", code)
	}
	for _, p := range pairs {
		_, err := v.Entry(p.preview)
		if gone := err != nil; gone != (p.file == ids["lake.jpg"]) {
			t.Errorf("preview of %s: gone = %v", p.file, gone)
		}
	}
}
