package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

const flattenRun = "/api/folders/flatten/run"

// awaitFlatten polls the run until want says so, or fails.
func awaitFlatten(t *testing.T, c *testClient, want func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		w, status := c.json(http.MethodGet, flattenRun, nil)
		if w.Code == http.StatusOK && want(status) {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run never got there: %d %v", w.Code, status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// aLibrary is a folder of films one and two folders down.
func aLibrary(t *testing.T, c *testClient) {
	t.Helper()
	c.mkdir("/films")
	c.mkdir("/films/action")
	c.mkdir("/films/action/matrix")
	c.upload("loose.mkv", "/films", []byte("loose"))
	c.upload("matrix.mkv", "/films/action/matrix", []byte("matrix"))
	c.upload("heat.mkv", "/films/action", []byte("heat"))
}

func filesUnder(t *testing.T, c *testClient, dir string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, f := range c.survey(t, dir).Files {
		out[f.Dir+"/"+f.Name] = true
	}
	return out
}

// The whole path: asked once, carried out by the server, the emptied folders
// cleared up, and nothing left for a second plan to do.
func TestFlattenRunsOnTheServer(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aLibrary(t, c)

	w, started := c.json(http.MethodPost, flattenRun, map[string]any{"path": "/films", "prune": true})
	if w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %v", w.Code, started)
	}
	done := awaitFlatten(t, c, finished)
	if done["id"] != started["id"] {
		t.Errorf("a different run finished: %v, started %v", done["id"], started["id"])
	}
	result, _ := done["result"].(map[string]any)
	if result["files"] != float64(2) || result["moved"] != float64(2) || result["removed"] != float64(2) ||
		result["path"] != "/films" || result["from"] != "top" {
		t.Fatalf("result: %v", result)
	}

	filed := filesUnder(t, c, "/films")
	for _, want := range []string{"/films/loose.mkv", "/films/matrix.mkv", "/films/heat.mkv"} {
		if !filed[want] {
			t.Errorf("%s is not there after the run: %v", want, filed)
		}
	}
	for _, folder := range c.survey(t, "/films").Folders {
		t.Errorf("%s was left behind", folder.Path)
	}

	w, again := c.json(http.MethodGet, "/api/folders/flatten?path=/films", nil)
	if moves, _ := again["moves"].([]any); w.Code != http.StatusOK || len(moves) != 0 {
		t.Errorf("a second plan: %d, %d moves", w.Code, len(moves))
	}
}

// The run takes the plan's own questions: a level kept, and the folders left
// alone when clearing up was not asked for.
func TestFlattenTakesThePlansOptions(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aLibrary(t, c)

	if w, body := c.json(http.MethodPost, flattenRun, map[string]any{"path": "/films", "keep": 1}); w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %v", w.Code, body)
	}
	result, _ := awaitFlatten(t, c, finished)["result"].(map[string]any)
	if result["keep"] != float64(1) || result["moved"] != float64(1) || result["removed"] != float64(0) {
		t.Fatalf("result: %v", result)
	}
	if !filesUnder(t, c, "/films")["/films/action/matrix.mkv"] {
		t.Error("matrix.mkv did not come up into the one level kept")
	}
}

// A run that cannot start is refused as the request it is.
func TestFlattenRefusesWhatItCannotPlan(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aLibrary(t, c)

	for name, body := range map[string]map[string]any{
		"no such folder": {"path": "/nowhere"},
		"negative keep":  {"path": "/films", "keep": -1},
		"unknown end":    {"path": "/films", "keep": 1, "from": "middle"},
	} {
		if w, got := c.json(http.MethodPost, flattenRun, body); w.Code == http.StatusAccepted || w.Code == http.StatusOK {
			t.Errorf("%s: started a run: %d %v", name, w.Code, got)
		}
	}
	if w, status := c.json(http.MethodGet, flattenRun, nil); w.Code != http.StatusOK || status["id"] != nil {
		t.Errorf("a refused start left a run behind: %d %v", w.Code, status)
	}
}

// One at a time across both of the organizer's jobs: a flatten is refused
// while a filing by date is going, and the other way about, since each would
// rearrange a tree the other planned from.
func TestFlattenAndDateFilingRefuseEachOther(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aLibrary(t, c)
	aRoll(t, c, "/roll")

	release := holdDateFiling(t, c, "/roll")
	w, busy := c.json(http.MethodPost, flattenRun, map[string]any{"path": "/films"})
	if w.Code != http.StatusConflict || busy["code"] != "ORGANIZE_BUSY" {
		t.Errorf("a flatten during a filing: %d %v, want 409 ORGANIZE_BUSY", w.Code, busy)
	}
	release()
	awaitDateFiling(t, c, func(s map[string]any) bool { return s["running"] == false })

	release = holdFlatten(t, c, "/films")
	defer release()
	w, busy = c.json(http.MethodPost, dateFileRun, map[string]any{"path": "/roll"})
	if w.Code != http.StatusConflict || busy["code"] != "ORGANIZE_BUSY" {
		t.Errorf("a filing during a flatten: %d %v, want 409 ORGANIZE_BUSY", w.Code, busy)
	}
	// And the same flatten again joins the one going.
	if w, joined := c.json(http.MethodPost, flattenRun, map[string]any{"path": "/films"}); w.Code != http.StatusOK {
		t.Errorf("the same flatten again: %d %v, want 200 joining it", w.Code, joined)
	}
}

// Stop ends the run and keeps it; locking the vault ends it and forgets it.
func TestFlattenStopsAndEndsWithTheLock(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aLibrary(t, c)

	if w, body := c.json(http.MethodPost, flattenRun, map[string]any{"path": "/films"}); w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %v", w.Code, body)
	}
	if w, _ := c.json(http.MethodDelete, flattenRun, nil); w.Code != http.StatusOK {
		t.Fatalf("stop: %d", w.Code)
	}
	if result, _ := awaitFlatten(t, c, finished)["result"].(map[string]any); result["files"] != float64(2) {
		t.Errorf("result: %v", result)
	}

	release := holdFlatten(t, c, "/films")
	defer release()
	if !c.server.flattens.running() {
		t.Error("a run going is not reported as running, so it would not hold off the idle lock")
	}
	if w, _ := c.json(http.MethodPost, "/api/vault/lock", nil); w.Code != http.StatusOK {
		t.Fatalf("lock: %d", w.Code)
	}
	if status := c.server.flattens.status(); status.ID != "" || status.Running {
		t.Errorf("the run outlived the lock: %+v", status)
	}
}

// holdFlatten puts a run in the watch under the scope a real ask for dir alone
// would use, and keeps it going until the function returned is called.
func holdFlatten(t *testing.T, c *testClient, dir string) (release func()) {
	t.Helper()

	scope := flattenScope(vault.MainScope, dir, vault.FlattenRunOptions{
		FlattenOptions: vault.FlattenOptions{From: vault.FromTop},
	})
	gate := make(chan struct{})
	_, outcome := c.server.flattens.start(scope,
		func(ctx context.Context, onProgress func(vault.FlattenRun)) (*vault.FlattenRun, error) {
			onProgress(vault.FlattenRun{OrganizeRun: vault.OrganizeRun{Path: dir, Files: 2}})
			select {
			case <-gate:
			case <-ctx.Done():
			}
			return &vault.FlattenRun{OrganizeRun: vault.OrganizeRun{Path: dir, Files: 2, Stopped: true}}, nil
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
