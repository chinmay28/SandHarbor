package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

func (c *testClient) activity(t *testing.T, query string) (int, []map[string]any) {
	t.Helper()
	w, body := c.json(http.MethodGet, "/api/activity"+query, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("activity: %d %s", w.Code, w.Body.String())
	}
	raw, _ := body["entries"].([]any)
	entries := make([]map[string]any, 0, len(raw))
	for _, e := range raw {
		entries = append(entries, e.(map[string]any))
	}
	return int(body["total"].(float64)), entries
}

// A delete from the gallery is in the log when it is over: what it was, how
// it came out, how long it took, and how long each account took to answer.
func TestADeleteIsWrittenToTheActivityLog(t *testing.T) {
	c := newTestClient(t)
	ids := galleryWithPreviews(t, c, "lake.jpg", "hill.jpg")

	if total, _ := c.activity(t, ""); total != 0 {
		t.Fatalf("the log holds %d entries before anything was deleted", total)
	}
	c.json(http.MethodPost, "/api/gallery/delete", map[string]any{"ids": []string{ids["lake.jpg"]}})
	c.pollEraseRuns(t)
	c.json(http.MethodPost, "/api/gallery/delete", map[string]any{"ids": []string{ids["hill.jpg"]}})
	c.pollEraseRuns(t)

	total, entries := c.activity(t, "")
	if total != 2 || len(entries) != 2 {
		t.Fatalf("the log holds %d entries (%v), want the two deletes", total, entries)
	}
	newest := entries[0]
	if newest["kind"] != "delete" || newest["what"] != "/Photos/hill.jpg" || newest["outcome"] != "done" ||
		newest["files"] != float64(1) || newest["of"] != float64(1) || newest["started_at"] == nil {
		t.Errorf("entry = %v", newest)
	}
	accounts, _ := newest["accounts"].([]any)
	if len(accounts) != 3 {
		t.Errorf("accounts = %v, want the three the picture's parts were on", newest["accounts"])
	}

	// A page at a time, newest first.
	if total, page := c.activity(t, "?offset=1&limit=1"); total != 2 || len(page) != 1 || page[0]["what"] != "/Photos/lake.jpg" {
		t.Errorf("the second page = %v of %d", page, total)
	}
	if w, _ := c.json(http.MethodGet, "/api/activity?limit=x", nil); w.Code != http.StatusBadRequest {
		t.Errorf("a limit that is not a number: %d", w.Code)
	}

	w, body := c.json(http.MethodDelete, "/api/activity", nil)
	if w.Code != http.StatusOK || body["total"] != float64(0) {
		t.Errorf("clearing the log: %d %v", w.Code, body)
	}
}

// How a delete ended is how its entry reads, and one inside a sub vault is
// logged without its names.
func TestEraseActivitySaysHowItEnded(t *testing.T) {
	started := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	plan := &erasePlan{label: "46 items", total: 46}
	report := &eraseReport{Deleted: 12, Folders: 1, Warnings: []string{"part 2 on Box: refused"}}
	timings := []vault.AccountTiming{{Name: "Box", Parts: 12, TotalMS: 9000, SlowestMS: 4000}}

	for _, c := range []struct {
		err     error
		outcome string
		message string
	}{
		{nil, vault.ActivityDone, ""},
		{context.Canceled, vault.ActivityStopped, ""},
		{fmt.Errorf("wrapped: %w", context.DeadlineExceeded), vault.ActivityStopped, ""},
		{errors.New("the index could not be written"), vault.ActivityFailed, "the index could not be written"},
	} {
		a := eraseActivity(plan, report, c.err, started, 90*time.Second, timings)
		if a.Outcome != c.outcome || a.Error != c.message {
			t.Errorf("%v: outcome %q error %q", c.err, a.Outcome, a.Error)
		}
		if a.Kind != "delete" || a.What != "46 items" || a.TookMS != 90000 || a.Files != 12 || a.Folders != 1 ||
			a.Of != 46 || !a.StartedAt.Equal(started) || len(a.Notes) != 1 || len(a.Accounts) != 1 {
			t.Errorf("entry = %+v", a)
		}
	}

	hidden := eraseActivity(&erasePlan{label: "/Secret/diary.txt", total: 1, private: true}, report, nil, started, time.Second, nil)
	if hidden.What != "items in a sub vault" || len(hidden.Notes) != 0 || hidden.NotesLeftOut != 1 {
		t.Errorf("a sub vault's delete is logged as %+v", hidden)
	}
	if a := eraseActivity(plan, nil, vault.ErrLocked, started, 0, nil); a.Outcome != vault.ActivityFailed || a.Files != 0 {
		t.Errorf("a delete with no report: %+v", a)
	}
}
