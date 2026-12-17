package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

const dateFileRun = "/api/folders/date-sort/run"

// awaitDateFiling polls the run until want says so, or fails.
func awaitDateFiling(t *testing.T, c *testClient, want func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		w, status := c.json(http.MethodGet, dateFileRun, nil)
		if w.Code == http.StatusOK && want(status) {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run never got there: %d %v", w.Code, status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// aRoll is a flat folder of three dated files, the tool's own case.
func aRoll(t *testing.T, c *testClient, dir string) {
	t.Helper()
	c.mkdir(dir)
	c.uploadAt("one.jpg", dir, []byte("one"), time.Date(2026, time.January, 14, 9, 0, 0, 0, time.UTC))
	c.uploadAt("two.jpg", dir, []byte("two"), time.Date(2026, time.January, 30, 9, 0, 0, 0, time.UTC))
	c.uploadAt("old.jpg", dir, []byte("old"), time.Date(2025, time.July, 4, 9, 0, 0, 0, time.UTC))
}

// The whole path: asked once, carried out by the server, and found finished by
// whoever asks afterwards — with nothing left for a second plan to do.
func TestDateFilingRunsOnTheServer(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aRoll(t, c, "/roll")

	w, started := c.json(http.MethodPost, dateFileRun, map[string]any{"path": "/roll"})
	if w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %v", w.Code, started)
	}
	if started["id"] == nil || started["id"] == "" {
		t.Fatalf("a started run has no id: %v", started)
	}

	done := awaitDateFiling(t, c, finished)
	if done["id"] != started["id"] {
		t.Errorf("a different run finished: %v, started %v", done["id"], started["id"])
	}
	result, _ := done["result"].(map[string]any)
	if result["files"] != float64(3) || result["done"] != float64(3) || result["moved"] != float64(3) ||
		result["unmoved"] != float64(0) || result["folders"] != float64(2) {
		t.Fatalf("result: %v", result)
	}
	if result["path"] != "/roll" || result["grain"] != "month" {
		t.Errorf("the result does not say what it filed: %v", result)
	}

	filed := map[string]bool{}
	for _, f := range c.survey(t, "/roll").Files {
		filed[f.Dir+"/"+f.Name] = true
	}
	for _, want := range []string{
		"/roll/2026/January/one.jpg",
		"/roll/2026/January/two.jpg",
		"/roll/2025/July/old.jpg",
	} {
		if !filed[want] {
			t.Errorf("%s is not there after the run", want)
		}
	}
	if again := c.datePlan(t, "/roll", "&deep=1"); len(again.Moves) != 0 {
		t.Errorf("a second plan still has %d moves", len(again.Moves))
	}
}

// The run takes the plan's own questions: by year, everything under the
// folder, and the folders that leaves empty removed.
func TestDateFilingTakesThePlansOptions(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aRoll(t, c, "/roll/phone")

	w, body := c.json(http.MethodPost, dateFileRun, map[string]any{
		"path": "/roll", "grain": "year", "deep": true, "prune": true,
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %v", w.Code, body)
	}
	result, _ := awaitDateFiling(t, c, finished)["result"].(map[string]any)
	if result["moved"] != float64(3) || result["removed"] != float64(1) || result["deep"] != true {
		t.Fatalf("result: %v", result)
	}

	survey := c.survey(t, "/roll")
	filed := map[string]bool{}
	for _, f := range survey.Files {
		filed[f.Dir+"/"+f.Name] = true
	}
	if !filed["/roll/2026/one.jpg"] || !filed["/roll/2025/old.jpg"] {
		t.Errorf("not filed by year: %v", filed)
	}
	for _, folder := range survey.Folders {
		if folder.Path == "/roll/phone" {
			t.Error("/roll/phone was left behind, empty")
		}
	}
}

// A run that cannot start is refused as the request it is, not started and
// left to fail.
func TestDateFilingRefusesWhatItCannotPlan(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aRoll(t, c, "/roll")

	for name, body := range map[string]map[string]any{
		"no such folder": {"path": "/nowhere"},
		"unknown grain":  {"path": "/roll", "grain": "week"},
		"absurd offset":  {"path": "/roll", "offset": 99999},
	} {
		if w, got := c.json(http.MethodPost, dateFileRun, body); w.Code == http.StatusAccepted || w.Code == http.StatusOK {
			t.Errorf("%s: started a run: %d %v", name, w.Code, got)
		}
	}
	if w, status := c.json(http.MethodGet, dateFileRun, nil); w.Code != http.StatusOK || status["id"] != nil {
		t.Errorf("a refused start left a run behind: %d %v", w.Code, status)
	}
}

// One at a time: asking for the same filing again joins the run going, and
// asking for another is told to wait. Held open by a job that does not end
// until the test lets it, so there is a run going to ask about.
func TestDateFilingIsOneAtATime(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aRoll(t, c, "/roll")
	c.mkdir("/other")

	release := holdDateFiling(t, c, "/roll")
	defer release()

	w, joined := c.json(http.MethodPost, dateFileRun, map[string]any{"path": "/roll"})
	if w.Code != http.StatusOK {
		t.Fatalf("the same filing again: %d %v, want 200 joining it", w.Code, joined)
	}
	if joined["running"] != true {
		t.Errorf("joined a run that is not running: %v", joined)
	}

	w, busy := c.json(http.MethodPost, dateFileRun, map[string]any{"path": "/other"})
	if w.Code != http.StatusConflict || busy["code"] != "ORGANIZE_BUSY" {
		t.Errorf("another folder's filing: %d %v, want 409 ORGANIZE_BUSY", w.Code, busy)
	}
	// And the same folder asked a different question is a different filing.
	w, busy = c.json(http.MethodPost, dateFileRun, map[string]any{"path": "/roll", "grain": "year"})
	if w.Code != http.StatusConflict {
		t.Errorf("the same folder by year: %d %v, want 409", w.Code, busy)
	}
}

// Stop ends the run and keeps it: its counts stand as the result.
func TestDateFilingStops(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aRoll(t, c, "/roll")

	if w, body := c.json(http.MethodPost, dateFileRun, map[string]any{"path": "/roll"}); w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %v", w.Code, body)
	}
	if w, _ := c.json(http.MethodDelete, dateFileRun, nil); w.Code != http.StatusOK {
		t.Fatalf("stop: %d", w.Code)
	}
	done := awaitDateFiling(t, c, finished)
	// Three files are one batch, so the stop landed before it, in it or after
	// it — and each of those is a result that adds up.
	result, _ := done["result"].(map[string]any)
	if result["files"] != float64(3) {
		t.Errorf("result: %v", result)
	}
	if result["done"] != float64(0) && result["done"] != float64(3) {
		t.Errorf("a stopped run counted part of a batch: %v", result)
	}
}

// Locking the vault ends the run and forgets it, as it does every job that
// writes the index: the next page to ask is told there is nothing going.
func TestDateFilingEndsWithTheLock(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aRoll(t, c, "/roll")

	release := holdDateFiling(t, c, "/roll")
	defer release()

	if w, _ := c.json(http.MethodPost, "/api/vault/lock", nil); w.Code != http.StatusOK {
		t.Fatalf("lock: %d", w.Code)
	}
	if status := c.server.dateFiles.status(); status.ID != "" || status.Running {
		t.Errorf("the run outlived the lock: %+v", status)
	}
}

// A run going holds off the idle lock, like every other job: it is the vault
// being used, whether or not a page is open on it.
func TestDateFilingCountsAsRunning(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 3)
	aRoll(t, c, "/roll")

	if c.server.dateFiles.running() {
		t.Fatal("a run is going before one was asked for")
	}
	release := holdDateFiling(t, c, "/roll")
	if !c.server.dateFiles.running() {
		t.Error("a run going is not reported as running")
	}
	release()
	awaitDateFiling(t, c, func(s map[string]any) bool { return s["running"] == false })
}

// holdDateFiling puts a run in the watch under the scope a real ask for dir
// alone would use, and keeps it going until the function returned is called —
// a real one over three files is finished before a second request can find it.
func holdDateFiling(t *testing.T, c *testClient, dir string) (release func()) {
	t.Helper()

	scope := dateFileScope(vault.MainScope, dir, vault.DateFileOptions{
		DateSortOptions: vault.DateSortOptions{Grain: vault.ByMonth},
	})
	gate := make(chan struct{})
	_, outcome := c.server.dateFiles.start(scope,
		func(ctx context.Context, onProgress func(vault.DateFiling)) (*vault.DateFiling, error) {
			onProgress(vault.DateFiling{OrganizeRun: vault.OrganizeRun{Path: dir, Files: 3}})
			select {
			case <-gate:
			case <-ctx.Done():
			}
			return &vault.DateFiling{OrganizeRun: vault.OrganizeRun{Path: dir, Files: 3, Stopped: true}}, nil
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
