package davfs

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/chinmay28/SandHarbor/internal/provider"
	"github.com/chinmay28/SandHarbor/internal/vault"
)

// A storage policy is the vault's to honour, so a file sent over WebDAV —
// which names no clouds and knows nothing of policies — lands where its
// folder's policy says, and is refused where the policy's quota is full.

func TestAPutFollowsTheFoldersStoragePolicy(t *testing.T) {
	v := newTestVault(t)
	// Three more accounts, so the policy's clouds are not simply all of them.
	var extra []string
	for _, name := range []string{"d", "e", "f"} {
		cfg, err := v.AddProvider(context.Background(), provider.Config{
			Kind:    provider.KindLocal,
			Name:    "cloud-" + name,
			Options: map[string]string{"path": t.TempDir() + "/" + name},
		})
		if err != nil {
			t.Fatalf("AddProvider: %v", err)
		}
		extra = append(extra, cfg.ID)
	}
	sort.Strings(extra)

	if err := v.Mkdir(vault.MainScope, "/photos"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	policy, err := v.SetStoragePolicy("", vault.StoragePolicySettings{Name: "Photos", Accounts: extra})
	if err != nil {
		t.Fatalf("SetStoragePolicy: %v", err)
	}
	if err := v.AssignStoragePolicy("/photos", policy.ID); err != nil {
		t.Fatalf("AssignStoragePolicy: %v", err)
	}

	srv := newTestServer(t, v)
	for i := 0; i < 4; i++ {
		// Several, because with no policy each would pick three of the six
		// at random and one alone could land on these by chance.
		name := "/photos/" + string(rune('a'+i)) + ".jpg"
		resp := do(t, srv, "PUT", "/dav"+name, bytes.NewReader(payload(3000)), nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("PUT %s = %d, want 201", name, resp.StatusCode)
		}
		entry, err := v.EntryByPath(vault.MainScope, name)
		if err != nil {
			t.Fatalf("EntryByPath: %v", err)
		}
		got := entry.Providers()
		sort.Strings(got)
		if len(got) != 3 || got[0] != extra[0] || got[1] != extra[1] || got[2] != extra[2] {
			t.Fatalf("%s is on %v, want the policy's clouds %v", name, got, extra)
		}
	}
}

func TestAPutPastTheQuotaIsInsufficientStorage(t *testing.T) {
	v := newTestVault(t)
	for _, dir := range []string{"/box", "/out"} {
		if err := v.Mkdir(vault.MainScope, dir); err != nil {
			t.Fatalf("Mkdir: %v", err)
		}
	}
	policy, err := v.SetStoragePolicy("", vault.StoragePolicySettings{Name: "Small", QuotaBytes: 5000})
	if err != nil {
		t.Fatalf("SetStoragePolicy: %v", err)
	}
	if err := v.AssignStoragePolicy("/box", policy.ID); err != nil {
		t.Fatalf("AssignStoragePolicy: %v", err)
	}
	srv := newTestServer(t, v)

	if resp := do(t, srv, "PUT", "/dav/box/a.bin", bytes.NewReader(payload(3000)), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("a PUT that fits = %d, want 201", resp.StatusCode)
	}
	over := do(t, srv, "PUT", "/dav/box/b.bin", bytes.NewReader(payload(3000)), nil)
	if over.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("a PUT past the quota = %d, want 507", over.StatusCode)
	}
	// The words go with the status, not with the one the handler first chose.
	if said, _ := io.ReadAll(over.Body); !strings.Contains(string(said), "quota") {
		t.Fatalf("a PUT past the quota said %q, want it to name the quota", said)
	}
	if got := names(t, v, "/box"); len(got) != 1 {
		t.Fatalf("/box holds %v, want only the file that fitted", got)
	}

	// A file sent in parts is put together and then refused the same way.
	resp := do(t, srv, "PUT", "/dav/box/c.bin", bytes.NewReader(payload(3000)),
		map[string]string{"Content-Range": "bytes 0-2999/3000"})
	if resp.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("a PUT in parts past the quota = %d, want 507", resp.StatusCode)
	}

	// And a MOVE into the folder is bytes arriving in it too.
	if resp := do(t, srv, "PUT", "/dav/out/d.bin", bytes.NewReader(payload(3000)), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("a PUT outside the folder = %d, want 201", resp.StatusCode)
	}
	resp = do(t, srv, "MOVE", "/dav/out/d.bin", nil, map[string]string{"Destination": srv.URL + "/dav/box/d.bin"})
	if resp.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("a MOVE past the quota = %d, want 507", resp.StatusCode)
	}
	if got := names(t, v, "/out"); len(got) != 1 {
		t.Fatalf("/out holds %v, want the file that could not move", got)
	}

	// Replacing a file with one no larger still works on a full folder.
	if resp := do(t, srv, "PUT", "/dav/box/a.bin", bytes.NewReader(payload(2500)), nil); resp.StatusCode >= 300 {
		t.Fatalf("replacing a file within the quota = %d, want it stored", resp.StatusCode)
	}
}
