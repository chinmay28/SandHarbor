package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/chinmay28/SandHarbor/internal/provider"
	"github.com/chinmay28/SandHarbor/internal/vault"
)

// A file arriving over the share in parts is plaintext on the disk until its
// last part lands. Locking the vault takes the keys it would be stored with,
// so what had arrived goes with them — and a sender that carries on is told to
// start again rather than left adding to a file that is no longer there.
func TestLockingTheVaultGivesUpFilesArrivingInParts(t *testing.T) {
	dir := t.TempDir()
	s := &Server{VaultPath: filepath.Join(dir, "vault.sand"), WebDAV: true}
	handler, err := s.Handler()
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	v, err := s.Vault()
	if err != nil {
		t.Fatalf("Vault: %v", err)
	}
	const password = "a perfectly ordinary password"
	if err := v.Init(password, vault.PolicyStrict); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(v.AwaitBackupSync)
	t.Cleanup(v.AwaitReadHistory)
	if err := os.MkdirAll(filepath.Join(dir, "cloud"), 0o755); err != nil {
		t.Fatalf("creating the accounts' parent: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := v.AddProvider(context.Background(), provider.Config{
			Kind:    provider.KindLocal,
			Name:    "cloud-" + string(rune('a'+i)),
			Options: map[string]string{"path": filepath.Join(dir, "cloud", string(rune('a'+i)))},
		}); err != nil {
			t.Fatalf("AddProvider: %v", err)
		}
	}

	put := func(contentRange string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest("PUT", "/dav/film.mkv", bytes.NewReader(body))
		req.SetBasicAuth("anyone", password)
		req.Header.Set("Content-Range", contentRange)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	first := bytes.Repeat([]byte("a"), 1000)
	if w := put("bytes 0-999/3000", first); w.Code != http.StatusAccepted || w.Header().Get("Upload-Offset") != "1000" {
		t.Fatalf("the first part = %d, Upload-Offset %q", w.Code, w.Header().Get("Upload-Offset"))
	}
	spools := func() int {
		found, err := filepath.Glob(filepath.Join(dir, ".sand-upload-*"))
		if err != nil {
			t.Fatalf("Glob: %v", err)
		}
		return len(found)
	}
	if spools() != 1 {
		t.Fatalf("%d spools beside the vault with one file arriving, want 1", spools())
	}

	w := httptest.NewRecorder()
	s.handleVaultLock(w, httptest.NewRequest("POST", "/api/vault/lock", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("lock = %d (%s)", w.Code, w.Body.String())
	}
	if spools() != 0 {
		t.Errorf("%d spools left on the disk by a locked vault", spools())
	}

	// The share's password opens the vault again; the upload is not there.
	if w := put("bytes 1000-1999/3000", first); w.Code != http.StatusConflict || w.Header().Get("Upload-Offset") != "0" {
		t.Errorf("the next part after a lock = %d, Upload-Offset %q; want 409 and 0", w.Code, w.Header().Get("Upload-Offset"))
	}
}
