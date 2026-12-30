package server

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

func TestStoragePoliciesOverHTTP(t *testing.T) {
	c := newTestClient(t)
	c.setup("pw", 6)
	ids := c.providerIDs()
	c.mkdir("/photos")
	c.mkdir("/photos/raw")

	// Made in settings…
	w, policy := c.json(http.MethodPost, "/api/storage-policies", map[string]any{
		"name": "Photos", "accounts": ids[3:6], "replicate": true, "quota_bytes": 1000,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %v", w.Code, policy)
	}
	id := policy["id"].(string)

	// …refused when it makes no sense…
	w, body := c.json(http.MethodPost, "/api/storage-policies", map[string]any{"name": "photos"})
	if w.Code != http.StatusBadRequest || !strings.Contains(body["error"].(string), "already") {
		t.Errorf("a second policy of the same name = %d %v, want 400", w.Code, body)
	}
	w, _ = c.json(http.MethodPut, "/api/storage-policies/nope", map[string]any{"name": "x"})
	if w.Code != http.StatusNotFound {
		t.Errorf("editing a policy that is not there = %d, want 404", w.Code)
	}

	// …and given to a folder from its menu.
	w, body = c.json(http.MethodPost, "/api/storage-policies/assign", map[string]any{"path": "/photos", "policy": id})
	if w.Code != http.StatusOK {
		t.Fatalf("assign: %d %v", w.Code, body)
	}
	standing := body["storage_policy"].(map[string]any)
	if standing["name"] != "Photos" || standing["source"] != "/photos" {
		t.Errorf("standing = %v", standing)
	}

	// A folder under it says so in its listing, with the clouds an upload
	// will use, the quota, and that it replicates by the policy.
	w, listing := c.json(http.MethodGet, "/api/files?path=/photos/raw", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %v", w.Code, listing)
	}
	sp := listing["storage_policy"].(map[string]any)
	if sp["source"] != "/photos" || len(sp["accounts"].([]any)) != 3 {
		t.Errorf("listing's storage_policy = %v", sp)
	}
	quota := sp["quotas"].([]any)[0].(map[string]any)
	if quota["dir"] != "/photos" || quota["limit"] != float64(1000) {
		t.Errorf("listing's quota = %v", quota)
	}
	replicate := listing["replicate"].(map[string]any)
	if replicate["enabled"] != true || replicate["policy"] != "Photos" {
		t.Errorf("listing's replicate = %v", replicate)
	}
	_, top := c.json(http.MethodGet, "/api/files?path=/", nil)
	if top["policy_folders"].(map[string]any)["/photos"] != "Photos" {
		t.Errorf("policy_folders = %v", top["policy_folders"])
	}

	// An upload that names no clouds goes to the policy's.
	file := c.upload("a.jpg", "/photos/raw", bytes.Repeat([]byte("x"), 600))
	on := shardAccounts(t, file)
	for _, want := range ids[3:6] {
		if !on[want] {
			t.Errorf("the upload is on %v, want the policy's clouds %v", on, ids[3:6])
		}
	}

	// And one that would not fit is refused, saying which folder is full.
	result := c.uploadTo("b.jpg", "/photos", bytes.Repeat([]byte("x"), 600), nil)
	if ok, _ := result["ok"].(bool); ok {
		t.Fatalf("an upload past the quota was stored")
	}
	if msg := result["error"].(string); !strings.Contains(msg, "/photos is limited to") {
		t.Errorf("the refusal = %q", msg)
	}

	// So is a move into it.
	loose := c.upload("c.jpg", "/", bytes.Repeat([]byte("x"), 600))
	w, body = c.json(http.MethodPost, "/api/files/"+loose["id"].(string)+"/move", map[string]any{"dir": "/photos"})
	if w.Code != http.StatusInsufficientStorage || body["code"] != "QUOTA_EXCEEDED" {
		t.Errorf("a move past the quota = %d %v, want 507 QUOTA_EXCEEDED", w.Code, body)
	}

	// A child may not be given more room than its parent has.
	_, big := c.json(http.MethodPost, "/api/storage-policies", map[string]any{"name": "Big", "quota_bytes": 5000})
	w, body = c.json(http.MethodPost, "/api/storage-policies/assign", map[string]any{"path": "/photos/raw", "policy": big["id"]})
	if w.Code != http.StatusBadRequest || !strings.Contains(body["error"].(string), "cannot be larger") {
		t.Errorf("a child quota above its parent's = %d %v, want 400", w.Code, body)
	}

	// The list shows where each policy is used and how full it is.
	_, all := c.json(http.MethodGet, "/api/storage-policies", nil)
	policies := all["policies"].([]any)
	if len(policies) != 2 {
		t.Fatalf("policies = %v", policies)
	}
	photos := policies[1].(map[string]any)
	folders := photos["folders"].([]any)
	if photos["name"] != "Photos" || len(folders) != 1 || folders[0].(map[string]any)["used"] != float64(600) {
		t.Errorf("the Photos policy = %v", photos)
	}

	// Deleting it frees the folder.
	if w := c.do(http.MethodDelete, "/api/storage-policies/"+id, nil, ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", w.Code)
	}
	_, listing = c.json(http.MethodGet, "/api/files?path=/photos", nil)
	if _, still := listing["storage_policy"]; still {
		t.Errorf("a deleted policy still reaches /photos: %v", listing["storage_policy"])
	}
}
