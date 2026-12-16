package davfs

import (
	"bytes"
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// ---------------------------------------------------------------------------
// LOCK on a new name: held, not stored
// ---------------------------------------------------------------------------

const lockBody = `<?xml version="1.0" encoding="utf-8"?>` +
	`<D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope>` +
	`<D:locktype><D:write/></D:locktype></D:lockinfo>`

// lock takes a write lock the way a mounted share does before it writes, and
// returns the token the requests after it have to show.
func lock(t *testing.T, srv *httptest.Server, path string) string {
	t.Helper()
	resp := do(t, srv, "LOCK", path, strings.NewReader(lockBody), map[string]string{"Timeout": "Second-600"})
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("LOCK %s = %d, want 200 or 201", path, resp.StatusCode)
	}
	token := strings.Trim(resp.Header.Get("Lock-Token"), "<>")
	if token == "" {
		t.Fatalf("LOCK %s answered with no Lock-Token", path)
	}
	return token
}

func unlock(t *testing.T, srv *httptest.Server, path, token string) {
	t.Helper()
	resp := do(t, srv, "UNLOCK", path, nil, map[string]string{"Lock-Token": "<" + token + ">"})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("UNLOCK %s = %d, want 204", path, resp.StatusCode)
	}
}

// holding is the header that shows a lock token on a write.
func holding(token string) map[string]string {
	return map[string]string{"If": "(<" + token + ">)"}
}

// cloudObjects counts everything the vault has stored on its accounts, which
// in these tests are folders beside the vault file.
func cloudObjects(t *testing.T, v *vault.Vault) int {
	t.Helper()
	v.AwaitBackupSync()
	n := 0
	root := filepath.Join(filepath.Dir(v.Path()), "cloud")
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking the accounts: %v", err)
	}
	return n
}

// vaultFileChanged reports whether the index was written while fn ran, by the
// one trace a write leaves that a test can see from here: the vault file
// being a different one afterwards.
func vaultFileChanged(t *testing.T, v *vault.Vault, fn func()) bool {
	t.Helper()
	before, err := os.ReadFile(v.Path())
	if err != nil {
		t.Fatalf("reading the vault file: %v", err)
	}
	fn()
	after, err := os.ReadFile(v.Path())
	if err != nil {
		t.Fatalf("reading the vault file: %v", err)
	}
	return !bytes.Equal(before, after)
}

func has(t *testing.T, v *vault.Vault, path string) bool {
	t.Helper()
	_, err := v.EntryByPath(vault.MainScope, path)
	return err == nil
}

// The whole point: a mount locks every new name before it writes it, and that
// used to be an upload of its own — an empty file on every account and a
// write of the index — thrown away by the PUT a moment later.
func TestLockOnANewNameStoresNothing(t *testing.T) {
	v := newTestVault(t)
	srv := newTestServer(t, v)
	before := cloudObjects(t, v)

	var token string
	if vaultFileChanged(t, v, func() { token = lock(t, srv, "/dav/a.jpg") }) {
		t.Error("LOCK on a new name wrote the index")
	}
	if has(t, v, "/a.jpg") {
		t.Error("LOCK on a new name stored a file")
	}
	if after := cloudObjects(t, v); after != before {
		t.Errorf("LOCK on a new name put %d objects on the accounts", after-before)
	}

	// And yet the name is there, as RFC 4918 says it is: an empty file.
	resp := do(t, srv, "PROPFIND", "/dav/", nil, map[string]string{"Depth": "1"})
	if listing := readAll(t, resp); !strings.Contains(listing, "/dav/a.jpg") {
		t.Errorf("the locked name is missing from its folder's listing:\n%s", listing)
	}
	resp = do(t, srv, "PROPFIND", "/dav/a.jpg", nil, map[string]string{"Depth": "0"})
	if resp.StatusCode != http.StatusMultiStatus {
		t.Errorf("PROPFIND on the locked name = %d, want 207", resp.StatusCode)
	}
	if body := readAll(t, resp); !strings.Contains(body, "<D:getcontentlength>0</D:getcontentlength>") {
		t.Errorf("the locked name is not an empty file:\n%s", body)
	}
	resp = do(t, srv, "GET", "/dav/a.jpg", nil, nil)
	if resp.StatusCode != http.StatusOK || readAll(t, resp) != "" {
		t.Errorf("GET on the locked name = %d, want 200 and no bytes", resp.StatusCode)
	}

	unlock(t, srv, "/dav/a.jpg", token)
}

func TestLockPutUnlockStoresTheFileOnce(t *testing.T) {
	data := payload(300_000)

	// What one plain PUT of this file leaves on the accounts.
	plain := newTestVault(t)
	plainSrv := newTestServer(t, plain)
	base := cloudObjects(t, plain)
	if resp := do(t, plainSrv, "PUT", "/dav/a.jpg", bytes.NewReader(data), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT = %d, want 201", resp.StatusCode)
	}
	want := cloudObjects(t, plain) - base

	v := newTestVault(t)
	srv := newTestServer(t, v)
	base = cloudObjects(t, v)

	token := lock(t, srv, "/dav/a.jpg")
	resp := do(t, srv, "PUT", "/dav/a.jpg", bytes.NewReader(data), holding(token))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT under the lock = %d, want 201 or 204", resp.StatusCode)
	}
	if vaultFileChanged(t, v, func() { unlock(t, srv, "/dav/a.jpg", token) }) {
		t.Error("UNLOCK after a PUT wrote the index again")
	}

	if got := stored(t, v, "/a.jpg"); !bytes.Equal(got, data) {
		t.Fatalf("stored %d bytes, want the %d that were PUT", len(got), len(data))
	}
	if got := cloudObjects(t, v) - base; got != want {
		t.Errorf("LOCK, PUT, UNLOCK left %d objects on the accounts; a plain PUT leaves %d", got, want)
	}
	if got := names(t, v, "/"); !sameStrings(got, []string{"a.jpg"}) {
		t.Errorf("the folder holds %v, want the one file", got)
	}

	// Nothing is still holding the name: deleted, it is gone.
	if resp := do(t, srv, "DELETE", "/dav/a.jpg", nil, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204", resp.StatusCode)
	}
	if resp := do(t, srv, "GET", "/dav/a.jpg", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET after DELETE = %d, want 404: the name outlived its file", resp.StatusCode)
	}
}

// A client that locks a new name and lets it go without writing wanted the
// empty file the lock is specified to create. It gets one, at that point.
func TestLockThenUnlockLeavesAnEmptyFile(t *testing.T) {
	v := newTestVault(t)
	srv := newTestServer(t, v)

	token := lock(t, srv, "/dav/empty.txt")
	if has(t, v, "/empty.txt") {
		t.Fatal("the empty file was stored before anyone asked for it")
	}
	unlock(t, srv, "/dav/empty.txt", token)

	entry, err := v.EntryByPath(vault.MainScope, "/empty.txt")
	if err != nil {
		t.Fatalf("LOCK then UNLOCK left no file: %v", err)
	}
	if entry.Size != 0 {
		t.Errorf("the file left behind is %d bytes, want none", entry.Size)
	}
	if got := stored(t, v, "/empty.txt"); len(got) != 0 {
		t.Errorf("the file left behind reads back %d bytes", len(got))
	}
}

func TestLockOnAnExistingFileLeavesItAlone(t *testing.T) {
	v := newTestVault(t)
	srv := newTestServer(t, v)
	data := payload(5000)
	if _, _, err := v.Upload(context.Background(), vault.MainScope, "/", "a.jpg", data, vault.UploadOptions{}); err != nil {
		t.Fatalf("Upload: %v", err)
	}

	token := lock(t, srv, "/dav/a.jpg")
	resp := do(t, srv, "GET", "/dav/a.jpg", nil, nil)
	if got := readAll(t, resp); got != string(data) {
		t.Fatalf("a locked file reads back %d bytes, want its %d", len(got), len(data))
	}
	unlock(t, srv, "/dav/a.jpg", token)

	if got := stored(t, v, "/a.jpg"); !bytes.Equal(got, data) {
		t.Fatalf("LOCK and UNLOCK on a stored file changed it: %d bytes, want %d", len(got), len(data))
	}
}

func TestLockNeedsTheFolderToBeThere(t *testing.T) {
	v := newTestVault(t)
	srv := newTestServer(t, v)

	resp := do(t, srv, "LOCK", "/dav/nowhere/a.jpg", strings.NewReader(lockBody), nil)
	if resp.StatusCode < 400 {
		t.Fatalf("LOCK inside a folder that is not there = %d, want a refusal", resp.StatusCode)
	}
	resp = do(t, srv, "PROPFIND", "/dav/nowhere/a.jpg", nil, map[string]string{"Depth": "0"})
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("the refused name answers %d, want 404", resp.StatusCode)
	}
}

func TestDeletingAHeldNameLetsItGo(t *testing.T) {
	v := newTestVault(t)
	srv := newTestServer(t, v)

	token := lock(t, srv, "/dav/a.jpg")
	if resp := do(t, srv, "DELETE", "/dav/a.jpg", nil, holding(token)); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE of a held name = %d, want 204", resp.StatusCode)
	}
	if resp := do(t, srv, "GET", "/dav/a.jpg", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET after DELETE = %d, want 404", resp.StatusCode)
	}
	if got := names(t, v, "/"); len(got) != 0 {
		t.Errorf("the folder holds %v after the only name in it was deleted", got)
	}
}

// ---------------------------------------------------------------------------
// The filesystem's side of a held name
// ---------------------------------------------------------------------------

func TestHeldNameMovesWithoutBeingStored(t *testing.T) {
	v := newTestVault(t)
	fsys := New(v)
	ctx := context.Background()
	if err := v.Mkdir(vault.MainScope, "/Trip"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	fsys.reserved.hold("/a.tmp")

	if err := fsys.Rename(ctx, "/a.tmp", "/Trip/a.jpg"); err != nil {
		t.Fatalf("Rename of a held name: %v", err)
	}
	if _, err := fsys.Stat(ctx, "/a.tmp"); !os.IsNotExist(err) {
		t.Errorf("Stat of the old name = %v, want not found", err)
	}
	info, err := fsys.Stat(ctx, "/Trip/a.jpg")
	if err != nil || info.Size() != 0 || info.IsDir() {
		t.Fatalf("Stat of the new name = %v, %v; want an empty file", info, err)
	}
	if has(t, v, "/Trip/a.jpg") {
		t.Error("moving a held name stored a file")
	}

	if err := fsys.Rename(ctx, "/Trip/a.jpg", "/Nowhere/a.jpg"); !os.IsNotExist(err) {
		t.Errorf("Rename into a folder that is not there = %v, want not found", err)
	}
}

func TestRemovingOrRenamingAFolderLetsGoOfTheNamesInIt(t *testing.T) {
	v := newTestVault(t)
	fsys := New(v)
	ctx := context.Background()
	for _, dir := range []string{"/Gone", "/Moved"} {
		if err := v.Mkdir(vault.MainScope, dir); err != nil {
			t.Fatalf("Mkdir: %v", err)
		}
	}
	fsys.reserved.hold("/Gone/a.jpg")
	fsys.reserved.hold("/Moved/b.jpg")
	fsys.reserved.hold("/c.jpg")

	if err := fsys.RemoveAll(ctx, "/Gone"); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if err := fsys.Rename(ctx, "/Moved", "/Elsewhere"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if fsys.reserved.held("/Gone/a.jpg") || fsys.reserved.held("/Moved/b.jpg") {
		t.Error("a name is still held inside a folder that is no longer there")
	}
	if !fsys.reserved.held("/c.jpg") {
		t.Error("a name outside both folders was let go")
	}
}

func TestAFolderCannotBeMadeOverAHeldName(t *testing.T) {
	v := newTestVault(t)
	fsys := New(v)
	fsys.reserved.hold("/a")

	if err := fsys.Mkdir(context.Background(), "/a", 0o755); !os.IsExist(err) {
		t.Fatalf("Mkdir over a held name = %v, want already exists", err)
	}
}

func TestAStoredFileTakesTheNameFromAHeldOne(t *testing.T) {
	v := newTestVault(t)
	fsys := New(v)
	ctx := context.Background()
	fsys.reserved.hold("/a.jpg")

	f, err := fsys.OpenFile(ctx, "/a.jpg", os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	if _, err := f.Write([]byte("the real thing")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !fsys.reserved.held("/a.jpg") {
		t.Fatal("the name was let go before the file was stored")
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if fsys.reserved.held("/a.jpg") {
		t.Error("the name is still held after a file was stored at it")
	}

	// A listing shows the file once, not the file and the name it replaced.
	dir, err := fsys.OpenFile(ctx, "/", os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("OpenFile(/): %v", err)
	}
	infos, err := dir.Readdir(-1)
	if err != nil {
		t.Fatalf("Readdir: %v", err)
	}
	if len(infos) != 1 || infos[0].Size() != int64(len("the real thing")) {
		t.Fatalf("the folder lists %d entries, want the one stored file", len(infos))
	}
}

// ---------------------------------------------------------------------------
// Sub vault shares
// ---------------------------------------------------------------------------

// A sub vault's share is rebuilt whenever the sub vaults change, and a name
// held on it has to survive that: the PUT it is waiting for may be the next
// request.
func TestSubVaultShareHoldsNamesToo(t *testing.T) {
	v, sub := twoVaults(t)
	srv := newSharesServer(t, v)
	scope := vault.Scope(sub.ID)

	resp := doAs(t, srv, subPassword, "LOCK", "/sub/Taxes/Papers/new.pdf", strings.NewReader(lockBody), nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("LOCK on the sub vault's share = %d, want 201", resp.StatusCode)
	}
	token := strings.Trim(resp.Header.Get("Lock-Token"), "<>")
	if _, err := v.EntryByPath(scope, "/Papers/new.pdf"); err == nil {
		t.Fatal("LOCK on a new name stored a file in the sub vault")
	}

	resp = doAs(t, srv, subPassword, "PUT", "/sub/Taxes/Papers/new.pdf", strings.NewReader("a return"), holding(token))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT under the lock = %d", resp.StatusCode)
	}
	resp = doAs(t, srv, subPassword, "UNLOCK", "/sub/Taxes/Papers/new.pdf", nil, map[string]string{"Lock-Token": "<" + token + ">"})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("UNLOCK = %d, want 204", resp.StatusCode)
	}

	entry, err := v.EntryByPath(scope, "/Papers/new.pdf")
	if err != nil {
		t.Fatalf("the file is not in the sub vault: %v", err)
	}
	if entry.Size != int64(len("a return")) {
		t.Errorf("the sub vault's file is %d bytes, want %d", entry.Size, len("a return"))
	}
	// The main vault never saw the name.
	if has(t, v, "/Papers/new.pdf") {
		t.Error("the name leaked into the main vault")
	}
}
