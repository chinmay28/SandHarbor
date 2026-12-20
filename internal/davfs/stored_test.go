package davfs

import (
	"net/http"
	"sync"
	"testing"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// OnStored hears of each file once it is in the vault — sent whole or in
// parts — and of nothing that is not: a part with more to come, a body cut
// short, a folder made.
func TestOnStoredHearsOfEachFileStored(t *testing.T) {
	v := newTestVault(t)
	var (
		mu    sync.Mutex
		heard []string
	)
	h, err := Handler(v, Options{Prefix: "/dav", OnStored: func(entry *vault.Entry) {
		mu.Lock()
		defer mu.Unlock()
		// The entry is the one in the index by the time this is called.
		if found, err := v.Entry(entry.ID); err != nil || found.Path() != entry.Path() {
			t.Errorf("told of %s before it was in the vault: %v", entry.Path(), err)
		}
		heard = append(heard, entry.Path())
	}})
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	told := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), heard...)
	}

	if w := ask(h, "MKCOL", "/dav/films", nil, ""); w.Code != http.StatusCreated {
		t.Fatalf("MKCOL = %d", w.Code)
	}
	if w := ask(h, "PUT", "/dav/films/whole.ts", payload(3000), ""); w.Code != http.StatusCreated {
		t.Fatalf("PUT = %d (%s)", w.Code, w.Body.String())
	}
	if got := told(); len(got) != 1 || got[0] != "/films/whole.ts" {
		t.Fatalf("after a PUT, told of %v", got)
	}

	body := payload(9000)
	total := int64(len(body))
	wantOffset(t, "the first part", part(h, "/dav/films/parts.ts", 0, body[:4000], total), http.StatusAccepted, 4000)
	if got := told(); len(got) != 1 {
		t.Fatalf("told of %v with a part still to come", got)
	}
	if w := part(h, "/dav/films/parts.ts", 4000, body[4000:], total); w.Code != http.StatusCreated && w.Code != http.StatusAccepted {
		t.Fatalf("the last part = %d (%s)", w.Code, w.Body.String())
	}
	awaitStored(t, h, "/dav/films/parts.ts", total)
	// Asking after a file that is stored does not store it again.
	awaitStored(t, h, "/dav/films/parts.ts", total)
	if got := told(); len(got) != 2 || got[1] != "/films/parts.ts" {
		t.Fatalf("after a file in parts, told of %v", got)
	}

	// Replacing a file is storing one.
	if w := ask(h, "PUT", "/dav/films/whole.ts", payload(2000), ""); w.Code != http.StatusCreated && w.Code != http.StatusNoContent {
		t.Fatalf("PUT over a file = %d", w.Code)
	}
	if got := told(); len(got) != 3 || got[2] != "/films/whole.ts" {
		t.Errorf("after replacing a file, told of %v", got)
	}
}
