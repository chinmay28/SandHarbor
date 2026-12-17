package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

const pruneRun = "/api/folders/prune/run"

// awaitPrune polls the run until want says so, or fails.
func awaitPrune(t *testing.T, c *testClient, want func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		w, status := c.json(http.MethodGet, pruneRun, nil)
		if w.Code == http.StatusOK && want(status) {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run never got there: %d %v", w.Code, status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// aLeftover is a folder holding a tree of empty folders and one that is not.
func aLeftover(t *testing.T, c *testClient) {
	t.Helper()
	for _, dir := range []string{"/phone", "/phone/DCIM", "/phone/DCIM/2013", "/phone/empty", "/phone/kept"} {
		c.mkdir(dir)
	}
	c.upload("photo.jpg", "/phone/kept", []byte("photo"))
}

// The whole path: asked once, carried out by the server, and only what held
// nothing gone.
func TestPruneRunsOnTheServer(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aLeftover(t, c)

	w, started := c.json(http.MethodPost, pruneRun, map[string]any{"path": "/phone"})
	if w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %v", w.Code, started)
	}
	done := awaitPrune(t, c, finished)
	if done["id"] != started["id"] {
		t.Errorf("a different run finished: %v, started %v", done["id"], started["id"])
	}
	result, _ := done["result"].(map[string]any)
	if result["removed"] != float64(3) || result["kept"] != float64(0) || result["path"] != "/phone" {
		t.Fatalf("result: %v", result)
	}

	folders := c.survey(t, "/phone").Folders
	if len(folders) != 1 || folders[0].Path != "/phone/kept" {
		t.Errorf("left %v, want only /phone/kept", folders)
	}
}

// A folder that is not there is refused as the request it is, with no run.
func TestPruneRefusesAFolderThatIsNotThere(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)

	if w, got := c.json(http.MethodPost, pruneRun, map[string]any{"path": "/nowhere"}); w.Code != http.StatusNotFound {
		t.Errorf("a folder that is not there: %d %v, want 404", w.Code, got)
	}
	if w, status := c.json(http.MethodGet, pruneRun, nil); w.Code != http.StatusOK || status["id"] != nil {
		t.Errorf("a refused start left a run behind: %d %v", w.Code, status)
	}
}

// One of the organizer's runs at a time: a flatten or a filing makes its
// folders before it fills them, and a prune between would take them away.
func TestPruneAndTheOtherRunsRefuseEachOther(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aLeftover(t, c)
	aLibrary(t, c)
	aRoll(t, c, "/roll")

	release := holdFlatten(t, c, "/films")
	w, busy := c.json(http.MethodPost, pruneRun, map[string]any{"path": "/phone"})
	if w.Code != http.StatusConflict || busy["code"] != "ORGANIZE_BUSY" {
		t.Errorf("a prune during a flatten: %d %v, want 409 ORGANIZE_BUSY", w.Code, busy)
	}
	release()
	awaitFlatten(t, c, func(s map[string]any) bool { return s["running"] == false })

	release = holdDateFiling(t, c, "/roll")
	w, busy = c.json(http.MethodPost, pruneRun, map[string]any{"path": "/phone"})
	if w.Code != http.StatusConflict || busy["code"] != "ORGANIZE_BUSY" {
		t.Errorf("a prune during a filing: %d %v, want 409 ORGANIZE_BUSY", w.Code, busy)
	}
	release()
	awaitDateFiling(t, c, func(s map[string]any) bool { return s["running"] == false })

	release = holdPrune(t, c, "/phone")
	defer release()
	for name, ask := range map[string]struct {
		route string
		body  map[string]any
	}{
		"a flatten": {flattenRun, map[string]any{"path": "/films"}},
		"a filing":  {dateFileRun, map[string]any{"path": "/roll"}},
	} {
		w, busy := c.json(http.MethodPost, ask.route, ask.body)
		if w.Code != http.StatusConflict || busy["code"] != "ORGANIZE_BUSY" {
			t.Errorf("%s during a prune: %d %v, want 409 ORGANIZE_BUSY", name, w.Code, busy)
		}
	}
	if w, joined := c.json(http.MethodPost, pruneRun, map[string]any{"path": "/phone"}); w.Code != http.StatusOK {
		t.Errorf("the same prune again: %d %v, want 200 joining it", w.Code, joined)
	}
}

// The run holds off the idle lock, and locking the vault ends it.
func TestPruneEndsWithTheLock(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aLeftover(t, c)

	release := holdPrune(t, c, "/phone")
	defer release()
	if !c.server.prunes.running() {
		t.Error("a run going is not reported as running, so it would not hold off the idle lock")
	}
	if w, _ := c.json(http.MethodDelete, pruneRun, nil); w.Code != http.StatusOK {
		t.Fatalf("stop: %d", w.Code)
	}
	awaitPrune(t, c, finished)

	release = holdPrune(t, c, "/phone")
	if w, _ := c.json(http.MethodPost, "/api/vault/lock", nil); w.Code != http.StatusOK {
		t.Fatalf("lock: %d", w.Code)
	}
	if status := c.server.prunes.status(); status.ID != "" || status.Running {
		t.Errorf("the run outlived the lock: %+v", status)
	}
}

// holdPrune puts a run in the watch under the scope a real ask for dir would
// use, and keeps it going until the function returned is called.
func holdPrune(t *testing.T, c *testClient, dir string) (release func()) {
	t.Helper()

	gate := make(chan struct{})
	_, outcome := c.server.prunes.start(pruneScope(vault.MainScope, dir),
		func(ctx context.Context, onProgress func(vault.OrganizeRun)) (*vault.OrganizeRun, error) {
			onProgress(vault.OrganizeRun{Path: dir, Current: "clearing up the folders left empty"})
			select {
			case <-gate:
			case <-ctx.Done():
			}
			return &vault.OrganizeRun{Path: dir, Stopped: true}, nil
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
