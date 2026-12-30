package server

import (
	"net/http"
	"testing"
	"time"
)

// An Immich client names no clouds and knows nothing of storage policies, so
// what it uploads follows the policy on the folder the gallery files uploads
// under: the policy's clouds, and its quota — which the client is shown as
// its account's, and refused past in Immich's own words.
func TestImmichUploadsFollowTheFoldersStoragePolicy(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	ids := c.providerIDs()
	c.mkdir("/Photos")

	w, policy := c.json(http.MethodPost, "/api/storage-policies", map[string]any{
		"name": "Photos", "accounts": ids[1:3], "quota_bytes": 1 << 20,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %v", w.Code, policy)
	}
	id := policy["id"].(string)
	if w, body := c.json(http.MethodPost, "/api/storage-policies/assign", map[string]any{"path": "/Photos", "policy": id}); w.Code != http.StatusOK {
		t.Fatalf("assign: %d %v", w.Code, body)
	}

	taken := time.Date(2026, 12, 19, 16, 30, 0, 0, time.UTC)
	if _, status, code := i.upload("IMG_lake.jpg", picture(t, 600, 400, 30), taken); code != http.StatusCreated || status != "created" {
		t.Fatalf("upload: %d %s", code, status)
	}

	// It went to the policy's clouds and no others.
	_, listing := c.json(http.MethodGet, "/api/files?path=/Photos/2026/December", nil)
	files := listing["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("/Photos/2026/December holds %d files, want 1", len(files))
	}
	on := map[string]bool{}
	for _, s := range files[0].(map[string]any)["shards"].([]any) {
		on[s.(map[string]any)["provider_id"].(string)] = true
	}
	if len(on) != 2 || !on[ids[1]] || !on[ids[2]] {
		t.Fatalf("the upload is on %v, want the policy's clouds %v", on, ids[1:3])
	}

	// The account's quota is the folder's.
	var me struct {
		QuotaSizeInBytes  *int64 `json:"quotaSizeInBytes"`
		QuotaUsageInBytes int64  `json:"quotaUsageInBytes"`
	}
	i.get("/api/users/me", &me)
	if me.QuotaSizeInBytes == nil || *me.QuotaSizeInBytes != 1<<20 || me.QuotaUsageInBytes <= 0 {
		t.Fatalf("me: quota %v, usage %d", me.QuotaSizeInBytes, me.QuotaUsageInBytes)
	}

	// With room for all but one byte of the next picture, it is refused, and
	// nothing of it is kept.
	hill := picture(t, 640, 480, 90)
	if w, body := c.json(http.MethodPut, "/api/storage-policies/"+id, map[string]any{
		"name": "Photos", "accounts": ids[1:3], "quota_bytes": me.QuotaUsageInBytes + int64(len(hill)) - 1,
	}); w.Code != http.StatusOK {
		t.Fatalf("tighten: %d %v", w.Code, body)
	}
	_, _, code := i.upload("IMG_hill.jpg", hill, taken)
	if code != http.StatusBadRequest {
		t.Fatalf("an upload past the quota = %d, want 400", code)
	}
	if names := c.names("/Photos/2026/December"); names != "IMG_lake.jpg" {
		t.Fatalf("/Photos/2026/December holds %q after a refused upload", names)
	}
}
