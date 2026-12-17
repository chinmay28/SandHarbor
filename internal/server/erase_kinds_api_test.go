package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A delete by type names the kinds and the folder, and the machine finds the
// files: the kinds named go, at the depth asked for, as one background run,
// and everything else stays.
func TestDetachedEraseByKind(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)

	c.mkdir("/photos/2024")
	top := c.upload("a.jpg", "/photos", []byte("a"))["id"].(string)
	deep := c.upload("b.JPG", "/photos/2024", []byte("b"))["id"].(string)
	note := c.upload("c.txt", "/photos/2024", []byte("c"))["id"].(string)
	outside := c.upload("d.jpg", "/", []byte("d"))["id"].(string)

	w, body := c.json(http.MethodPost, "/api/delete", map[string]any{
		"kinds":  map[string]any{"path": "/photos", "exts": []string{".jpg"}, "deep": true},
		"detach": true,
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("delete by kind: %d %v", w.Code, body)
	}
	run, _ := body["run"].(map[string]any)
	if run["label"] != "every .jpg under /photos" {
		t.Errorf("label = %v, want every .jpg under /photos", run["label"])
	}

	runs := c.pollEraseRuns(t)
	if len(runs) != 1 {
		t.Fatalf("runs = %v, want one", runs)
	}
	report, _ := runs[0]["report"].(map[string]any)
	if report == nil || report["deleted"] != float64(2) {
		t.Errorf("report = %v, want 2 files", runs[0]["report"])
	}
	for _, id := range []string{top, deep} {
		if w, _ := c.json(http.MethodGet, "/api/files/"+id, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s is still there: %d", id, w.Code)
		}
	}
	for _, id := range []string{note, outside} {
		if w, _ := c.json(http.MethodGet, "/api/files/"+id, nil); w.Code != http.StatusOK {
			t.Errorf("%s was taken but should have stayed: %d", id, w.Code)
		}
	}
}

// Only what is directly in the folder, when that is what was asked.
func TestEraseByKindShallow(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)

	c.mkdir("/photos/2024")
	top := c.upload("a.jpg", "/photos", []byte("a"))["id"].(string)
	deep := c.upload("b.jpg", "/photos/2024", []byte("b"))["id"].(string)

	w, body := c.json(http.MethodPost, "/api/delete", map[string]any{
		"kinds": map[string]any{"path": "/photos", "exts": []string{"jpg"}},
	})
	if w.Code != http.StatusOK || body["deleted"] != float64(1) {
		t.Fatalf("shallow delete by kind: %d %v", w.Code, body)
	}
	if w, _ := c.json(http.MethodGet, "/api/files/"+top, nil); w.Code != http.StatusNotFound {
		t.Errorf("the file in the folder is still there: %d", w.Code)
	}
	if w, _ := c.json(http.MethodGet, "/api/files/"+deep, nil); w.Code != http.StatusOK {
		t.Errorf("the file below the folder was taken: %d", w.Code)
	}
}

// No kinds is a bad request, a folder that is not there is not found, and a
// kind with nothing of it is an ordinary answer that leaves no run behind.
func TestEraseByKindRefusals(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	c.upload("a.jpg", "/", []byte("a"))

	if w, _ := c.json(http.MethodPost, "/api/delete", map[string]any{
		"kinds": map[string]any{"path": "/"},
	}); w.Code != http.StatusBadRequest {
		t.Errorf("no kinds = %d, want 400", w.Code)
	}
	if w, _ := c.json(http.MethodPost, "/api/delete", map[string]any{
		"kinds": map[string]any{"path": "/nowhere", "exts": []string{".jpg"}}, "detach": true,
	}); w.Code != http.StatusNotFound {
		t.Errorf("missing folder = %d, want 404", w.Code)
	}
	w, body := c.json(http.MethodPost, "/api/delete", map[string]any{
		"kinds": map[string]any{"path": "/", "exts": []string{".mkv"}}, "detach": true,
	})
	if w.Code != http.StatusOK || body["deleted"] != float64(0) {
		t.Errorf("nothing of the kind = %d %v, want 200 and 0", w.Code, body)
	}
	if runs := c.pollEraseRuns(t); len(runs) != 0 {
		t.Errorf("a delete of nothing left a run behind: %v", runs)
	}
}

// A selection of tens of thousands of IDs is a request of a few megabytes,
// and it is read whole rather than cut off at a megabyte and refused as JSON
// that ended early.
func TestEraseReadsALargeSelectionWhole(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)

	kept := c.upload("kept.bin", "/", []byte("kept"))["id"].(string)
	gone := c.upload("gone.bin", "/", []byte("gone"))["id"].(string)

	const n = 42000
	targets := make([]map[string]any, 0, n+1)
	for i := 0; i < n; i++ {
		targets = append(targets, map[string]any{"id": fmt.Sprintf("00000000-0000-0000-0000-%012d", i)})
	}
	targets = append(targets, map[string]any{"id": gone})

	w, body := c.json(http.MethodPost, "/api/delete", map[string]any{"targets": targets})
	if w.Code != http.StatusOK {
		t.Fatalf("large selection: %d %v", w.Code, body)
	}
	if body["deleted"] != float64(1) {
		t.Errorf("deleted = %v, want 1", body["deleted"])
	}
	if missing, _ := body["missing"].([]any); len(missing) != n {
		t.Errorf("missing = %d, want %d", len(missing), n)
	}
	if w, _ := c.json(http.MethodGet, "/api/files/"+kept, nil); w.Code != http.StatusOK {
		t.Errorf("kept file is gone: %d", w.Code)
	}
}

// A body past the limit is refused as too large, not as JSON that ended early.
func TestDecodeJSONLimitSaysTooLarge(t *testing.T) {
	var out map[string]any
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":"`+strings.Repeat("x", 100)+`"}`))
	err := decodeJSONLimit(r, &out, 32)
	if err == nil || !strings.Contains(err.Error(), "larger than 32 bytes") {
		t.Errorf("err = %v, want too large", err)
	}

	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":"b"}`))
	if err := decodeJSONLimit(r, &out, 9); err != nil || out["a"] != "b" {
		t.Errorf("a body exactly at the limit: err = %v, out = %v", err, out)
	}
}
