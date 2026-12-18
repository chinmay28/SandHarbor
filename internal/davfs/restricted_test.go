package davfs

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// A restricted file is listed on the share, size and all, and its bytes are
// refused until restricted files are opened in the app.
func TestARestrictedFileIsListedButNotServed(t *testing.T) {
	v := newTestVault(t)
	srv := newTestServer(t, v)

	body := payload(5000)
	if resp := do(t, srv, "PUT", "/dav/diary.txt", bytes.NewReader(body), nil); resp.StatusCode >= 300 {
		t.Fatalf("PUT = %d", resp.StatusCode)
	}
	if err := v.SetRestrictionPassword("", "restricted pw"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.SetRestricted(vault.MainScope, "/diary.txt", true); err != nil {
		t.Fatal(err)
	}

	resp := do(t, srv, "PROPFIND", "/dav/", nil, map[string]string{"Depth": "1"})
	listing, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(listing), "diary.txt") || !strings.Contains(string(listing), "5000") {
		t.Fatalf("PROPFIND does not list the file with its size:\n%s", listing)
	}

	resp = do(t, srv, "GET", "/dav/diary.txt", nil, nil)
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusForbidden || bytes.Contains(got, body[:64]) {
		t.Fatalf("GET of a restricted file = %d with %d bytes", resp.StatusCode, len(got))
	}

	if _, err := v.OpenRestricted("restricted pw", 0); err != nil {
		t.Fatal(err)
	}
	resp = do(t, srv, "GET", "/dav/diary.txt", nil, nil)
	got, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, body) {
		t.Fatalf("GET once open = %d, %d bytes", resp.StatusCode, len(got))
	}
}
