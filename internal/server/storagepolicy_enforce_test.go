package server

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

// A policy given to a folder that already holds files is enforced from its
// line: the precheck says what would move, the run moves it, and a second ask
// is refused with the reason.
func TestEnforcingAStoragePolicyOverHTTP(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 6)
	ids := c.providerIDs()
	c.mkdir("/photos")

	result := c.uploadTo("a.jpg", "/photos", bytes.Repeat([]byte("x"), 900), ids[:3])
	if ok, _ := result["ok"].(bool); !ok {
		t.Fatalf("upload: %v", result)
	}

	_, policy := c.json(http.MethodPost, "/api/storage-policies", map[string]any{
		"name": "Photos", "accounts": ids[3:6],
	})
	id := policy["id"].(string)

	// A folder with no policy of its own has nothing to enforce.
	w, body := c.json(http.MethodGet, "/api/storage-policies/enforce?path=/photos", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("precheck with no policy = %d %v, want 404", w.Code, body)
	}

	if w, body := c.json(http.MethodPost, "/api/storage-policies/assign", map[string]any{"path": "/photos", "policy": id}); w.Code != http.StatusOK {
		t.Fatalf("assign: %d %v", w.Code, body)
	}

	w, check := c.json(http.MethodGet, "/api/storage-policies/enforce?path=/photos", nil)
	if w.Code != http.StatusOK || check["possible"] != true || check["moving"] != float64(1) {
		t.Fatalf("precheck = %d %v", w.Code, check)
	}
	first := check["checks"].([]any)[0].(map[string]any)
	if first["part"] != "clouds" || first["state"] != "todo" {
		t.Errorf("the clouds line = %v", first)
	}

	w, body = c.json(http.MethodPost, "/api/storage-policies/enforce", map[string]any{"path": "/photos"})
	if w.Code != http.StatusAccepted || body["run"] == nil {
		t.Fatalf("enforce = %d %v, want 202 and a run", w.Code, body)
	}
	if run := body["run"].(map[string]any); run["enforcing"] != "/photos" || run["detached"] != true {
		t.Errorf("the run = %v, want a background job naming its folder", run)
	}
	runs := c.pollRelocations(t)
	if len(runs) != 1 || runs[0]["error"] != nil || !strings.Contains(runs[0]["label"].(string), "Photos") {
		t.Fatalf("runs = %v", runs)
	}

	_, listing := c.json(http.MethodGet, "/api/files?path=/photos", nil)
	on := shardAccounts(t, listing["files"].([]any)[0].(map[string]any))
	for _, want := range ids[3:6] {
		if !on[want] || len(on) != 3 {
			t.Errorf("after enforcing the file is on %v, want %v", on, ids[3:6])
		}
	}

	// Nothing left to do, and that is said rather than started.
	w, body = c.json(http.MethodPost, "/api/storage-policies/enforce", map[string]any{"path": "/photos"})
	if w.Code != http.StatusConflict || body["code"] != "ENFORCE_BLOCKED" ||
		!strings.HasPrefix(body["error"].(string), "Nothing to do") || body["precheck"] == nil {
		t.Errorf("enforcing again = %d %v, want 409 ENFORCE_BLOCKED", w.Code, body)
	}
}

// One enforcement at a time for a folder, and cancelling it is the same
// gesture as stopping a move.
func TestAnEnforcementIsOneCancellableJobPerFolder(t *testing.T) {
	w := newRelocateWatch()
	stopped := false
	first, err := w.startEnforcement("Storage policy “P” — /a", "/a", func() { stopped = true })
	if err != nil {
		t.Fatalf("startEnforcement: %v", err)
	}
	if _, err := w.startEnforcement("again", "/a", func() {}); err == nil || !strings.Contains(err.Error(), "already being enforced") {
		t.Errorf("a second enforcement of the same folder = %v, want refused", err)
	}
	if _, err := w.startEnforcement("other", "/b", func() {}); err != nil {
		t.Errorf("another folder's enforcement = %v, want started", err)
	}

	if !w.stop(first.id) || !stopped {
		t.Fatalf("cancelling the job: stopped = %v", stopped)
	}
	first.finish(nil, nil, true)
	if run := w.forRun(first.id); run == nil || !run.Done || !run.Cancelled || run.Enforcing != "/a" {
		t.Errorf("the cancelled run = %+v", run)
	}
	if _, err := w.startEnforcement("after", "/a", func() {}); err != nil {
		t.Errorf("enforcing again after a cancel = %v, want started", err)
	}
}
