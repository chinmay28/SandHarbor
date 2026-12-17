package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

const timeFixRun = "/api/folders/timestamps/run"

// awaitTimeFix polls the run until want says so, or fails.
func awaitTimeFix(t *testing.T, c *testClient, want func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		w, status := c.json(http.MethodGet, timeFixRun, nil)
		if w.Code == http.StatusOK && want(status) {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run never got there: %d %v", w.Code, status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// anArrival is a folder dated the afternoon it was uploaded: a name that
// states its date, a clip with its date inside, and one with none.
func anArrival(t *testing.T, c *testClient) {
	t.Helper()
	if w, body := c.json(http.MethodPost, "/api/folders", map[string]any{"path": "/arrived"}); w.Code != http.StatusCreated {
		t.Fatalf("create /arrived: %d %v", w.Code, body)
	}
	uploaded := time.Date(2026, time.March, 1, 15, 0, 0, 0, time.UTC)
	c.uploadAt("IMG_20230514_101502.jpg", "/arrived", []byte("one"), uploaded)
	c.uploadAt("holiday.mp4", "/arrived", clip(time.Date(2022, time.August, 9, 18, 30, 0, 0, time.UTC)), uploaded)
	c.uploadAt("screen.mov", "/arrived", []byte("no header in here"), uploaded)
}

// The whole path: asked once, carried out by the server, and nothing left
// for a second plan to do.
func TestTimeFixRunsOnTheServer(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	anArrival(t, c)

	w, started := c.json(http.MethodPost, timeFixRun, map[string]any{"path": "/arrived", "read": true})
	if w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %v", w.Code, started)
	}
	done := awaitTimeFix(t, c, finished)
	if done["id"] != started["id"] {
		t.Errorf("a different run finished: %v, started %v", done["id"], started["id"])
	}
	result, _ := done["result"].(map[string]any)
	if result["files"] != float64(3) || result["named"] != float64(1) || result["fixed"] != float64(2) ||
		result["undated"] != float64(1) || result["path"] != "/arrived" || result["read"] != true {
		t.Fatalf("result: %v", result)
	}

	plan := c.timePlan(t, "/arrived", "")
	if len(plan.Fixes) != 0 || plan.Settled != 1 {
		t.Errorf("a second plan: %+v, want the name settled", plan)
	}
}

// A run that cannot start is refused as the request it is, with no run.
func TestTimeFixRefusesWhatItCannotPlan(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	anArrival(t, c)

	for name, body := range map[string]map[string]any{
		"no such folder":   {"path": "/nowhere"},
		"offset too large": {"path": "/arrived", "offset": 5000},
	} {
		if w, got := c.json(http.MethodPost, timeFixRun, body); w.Code == http.StatusAccepted || w.Code == http.StatusOK {
			t.Errorf("%s: started a run: %d %v", name, w.Code, got)
		}
	}
	if w, status := c.json(http.MethodGet, timeFixRun, nil); w.Code != http.StatusOK || status["id"] != nil {
		t.Errorf("a refused start left a run behind: %d %v", w.Code, status)
	}
}

// Filing by date plans from the dates this changes, so the two refuse each
// other; flattening and removing empty folders read no dates and go ahead.
func TestTimeFixAndDateFilingRefuseEachOther(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	anArrival(t, c)
	aRoll(t, c, "/roll")
	aLibrary(t, c)

	release := holdDateFiling(t, c, "/roll")
	w, busy := c.json(http.MethodPost, timeFixRun, map[string]any{"path": "/arrived"})
	if w.Code != http.StatusConflict || busy["code"] != "ORGANIZE_BUSY" {
		t.Errorf("a time fix during a filing: %d %v, want 409 ORGANIZE_BUSY", w.Code, busy)
	}
	release()
	awaitDateFiling(t, c, func(s map[string]any) bool { return s["running"] == false })

	release = holdTimeFix(t, c, "/arrived")
	defer release()
	w, busy = c.json(http.MethodPost, dateFileRun, map[string]any{"path": "/roll"})
	if w.Code != http.StatusConflict || busy["code"] != "ORGANIZE_BUSY" {
		t.Errorf("a filing during a time fix: %d %v, want 409 ORGANIZE_BUSY", w.Code, busy)
	}
	if w, body := c.json(http.MethodPost, flattenRun, map[string]any{"path": "/films"}); w.Code != http.StatusAccepted {
		t.Errorf("a flatten during a time fix: %d %v, want it started", w.Code, body)
	}
	awaitFlatten(t, c, finished)
	if w, joined := c.json(http.MethodPost, timeFixRun, map[string]any{"path": "/arrived"}); w.Code != http.StatusOK {
		t.Errorf("the same fix again: %d %v, want 200 joining it", w.Code, joined)
	}
}

// Stop ends the run and keeps it; the run holds off the idle lock, and
// locking the vault ends it.
func TestTimeFixStopsAndEndsWithTheLock(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	anArrival(t, c)

	release := holdTimeFix(t, c, "/arrived")
	if !c.server.timeFixes.running() {
		t.Error("a run going is not reported as running, so it would not hold off the idle lock")
	}
	if w, _ := c.json(http.MethodDelete, timeFixRun, nil); w.Code != http.StatusOK {
		t.Fatalf("stop: %d", w.Code)
	}
	if result, _ := awaitTimeFix(t, c, finished)["result"].(map[string]any); result["stopped"] != true {
		t.Errorf("result: %v, want stopped", result)
	}
	release()

	release = holdTimeFix(t, c, "/arrived")
	defer release()
	if w, _ := c.json(http.MethodPost, "/api/vault/lock", nil); w.Code != http.StatusOK {
		t.Fatalf("lock: %d", w.Code)
	}
	if status := c.server.timeFixes.status(); status.ID != "" || status.Running {
		t.Errorf("the run outlived the lock: %+v", status)
	}
}

// holdTimeFix puts a run in the watch under the scope a real ask for dir
// alone would use, and keeps it going until the function returned is called.
func holdTimeFix(t *testing.T, c *testClient, dir string) (release func()) {
	t.Helper()

	gate := make(chan struct{})
	_, outcome := c.server.timeFixes.start(timeFixScope(vault.MainScope, dir, vault.TimeFixRunOptions{}),
		func(ctx context.Context, onProgress func(vault.TimeFixRun)) (*vault.TimeFixRun, error) {
			onProgress(vault.TimeFixRun{Path: dir, Files: 3})
			select {
			case <-gate:
			case <-ctx.Done():
			}
			return &vault.TimeFixRun{Path: dir, Files: 3, Stopped: true}, nil
		}, time.Minute)
	if outcome != jobStarted {
		t.Fatalf("could not hold a run: outcome %d", outcome)
	}
	released := false
	return func() {
		if !released {
			released = true
			close(gate)
		}
	}
}
