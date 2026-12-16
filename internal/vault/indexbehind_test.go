package vault

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// behindVault is a test vault that writes its index behind its uploads, the
// way a server's does. Its backup is off unless a test turns it on, so that a
// second handle opened on a stale copy of the file (diskCopy) has nothing to
// push over the accounts.
func behindVault(t *testing.T) (*Vault, []string) {
	t.Helper()
	v, roots := newTestVault(t, 3)
	if _, err := v.SetBackupEnabled(context.Background(), false); err != nil {
		t.Fatalf("SetBackupEnabled: %v", err)
	}
	v.SetIndexWriteBehind(true)
	t.Cleanup(func() { _ = v.SettleIndex() })
	return v, roots
}

// diskCopy opens what the vault file holds right now as a vault of its own:
// the index a restart after a power cut would come back with.
func diskCopy(t *testing.T, v *Vault) *Vault {
	t.Helper()
	data, err := os.ReadFile(v.Path())
	if err != nil {
		t.Fatalf("read the vault file: %v", err)
	}
	path := filepath.Join(t.TempDir(), "vault.sand")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("copy the vault file: %v", err)
	}
	disk, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(disk.AwaitReadHistory)
	t.Cleanup(disk.AwaitBackupSync)
	if err := disk.Unlock(testPassword); err != nil {
		t.Fatalf("Unlock the copy: %v", err)
	}
	return disk
}

func has(t *testing.T, v *Vault, name string) bool {
	t.Helper()
	for _, n := range rootNames(t, v) {
		if n == name {
			return true
		}
	}
	return false
}

// shardObjects counts the part files in the account folders.
func shardObjects(t *testing.T, roots []string) int {
	t.Helper()
	n := 0
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		for _, e := range entries {
			if strings.Contains(e.Name(), "-c0000000-p") {
				n++
			}
		}
	}
	return n
}

func storeNow(t *testing.T, v *Vault, name, body string, opts UploadOptions) *Entry {
	t.Helper()
	e, _, err := v.Upload(context.Background(), MainScope, "/", name, []byte(body), opts)
	if err != nil {
		t.Fatalf("upload %s: %v", name, err)
	}
	return e
}

func TestWriteBehindIsOffUnlessAskedFor(t *testing.T) {
	v, _ := newTestVault(t, 3)
	if _, err := v.SetBackupEnabled(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if on, _ := v.IndexWriteBehind(); on {
		t.Fatal("a vault nobody configured should write its index on the spot")
	}
	storeNow(t, v, "now.txt", "x", UploadOptions{})
	if !has(t, diskCopy(t, v), "now.txt") {
		t.Fatal("with write-behind off, an upload is on disk when it returns")
	}
}

func TestWriteBehindAnUploadIsListedAtOnceAndOnDiskLater(t *testing.T) {
	v, _ := behindVault(t)

	e := storeNow(t, v, "soon.txt", "arrived", UploadOptions{})

	// The vault itself has the file the moment the upload returns...
	if !has(t, v, "soon.txt") {
		t.Fatal("the upload is not listed")
	}
	data, _, err := v.Fetch(context.Background(), e.ID)
	if err != nil || string(data) != "arrived" {
		t.Fatalf("Fetch = %q, %v", data, err)
	}
	// ...and the file on disk does not, which is the wait.
	if has(t, diskCopy(t, v), "soon.txt") {
		t.Fatal("the index was written on the upload; write-behind did nothing")
	}
	if !v.behind.pace.Owed() {
		t.Fatal("a deferred row with no write coming would never reach the disk")
	}

	if err := v.SettleIndex(); err != nil {
		t.Fatalf("SettleIndex: %v", err)
	}
	if !has(t, diskCopy(t, v), "soon.txt") {
		t.Fatal("the row is not on disk after the index settled")
	}
	if v.behind.pace.Owed() {
		t.Fatal("nothing changed since the write, so nothing should be owed")
	}
}

func TestWriteBehindWritesByItselfOnceTheWaitIsUp(t *testing.T) {
	v, _ := behindVault(t)
	// The pacer's wait, made short: the arithmetic of how long is tested on
	// its own in indexpace_test.go.
	v.behind.pace.after = func(_ time.Duration, f func()) backupTimer {
		return time.AfterFunc(20*time.Millisecond, f)
	}

	storeNow(t, v, "left-alone.txt", "x", UploadOptions{})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if has(t, diskCopy(t, v), "left-alone.txt") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("nobody asked for a write and none happened")
}

// The row on disk names the old parts until the write lands, so the old parts
// have to outlive the wait: a power cut inside it must come back to a file
// that opens.
func TestWriteBehindAReplacedFilesPartsOutliveTheWait(t *testing.T) {
	v, roots := behindVault(t)
	ctx := context.Background()

	storeNow(t, v, "same.txt", "first", UploadOptions{})
	if err := v.SettleIndex(); err != nil {
		t.Fatal(err)
	}
	if got := shardObjects(t, roots); got != 3 {
		t.Fatalf("%d part files after one upload, want 3", got)
	}

	second := storeNow(t, v, "same.txt", "second", UploadOptions{Overwrite: true})

	// Memory has moved on...
	data, _, err := v.Fetch(ctx, second.ID)
	if err != nil || string(data) != "second" {
		t.Fatalf("Fetch = %q, %v", data, err)
	}
	// ...the disk has not, and what it says is still true.
	if got := shardObjects(t, roots); got != 6 {
		t.Fatalf("%d part files during the wait, want both versions' (6)", got)
	}
	disk := diskCopy(t, v)
	old, err := disk.EntryByPath(MainScope, "/same.txt")
	if err != nil {
		t.Fatalf("the file on disk lost the row: %v", err)
	}
	data, _, err = disk.Fetch(ctx, old.ID)
	if err != nil || string(data) != "first" {
		t.Fatalf("a restart inside the wait would read %q, %v; want the version the disk names", data, err)
	}

	// Once the write has landed nothing names the old parts, and they go.
	if err := v.SettleIndex(); err != nil {
		t.Fatal(err)
	}
	if got := shardObjects(t, roots); got != 3 {
		t.Fatalf("%d part files after the write, want only the new version's (3)", got)
	}
	disk = diskCopy(t, v)
	now, err := disk.EntryByPath(MainScope, "/same.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, _, err = disk.Fetch(ctx, now.ID)
	if err != nil || string(data) != "second" {
		t.Fatalf("after the write the disk reads %q, %v", data, err)
	}
}

func TestWriteBehindFoldersAndRenamesWaitToo(t *testing.T) {
	v, _ := behindVault(t)
	ctx := context.Background()

	e := storeNow(t, v, "a.txt", "x", UploadOptions{})
	if err := v.SettleIndex(); err != nil {
		t.Fatal(err)
	}

	if err := v.Mkdir(MainScope, "/album"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if _, err := v.Move(ctx, e.ID, "/album", "b.txt"); err != nil {
		t.Fatalf("Move: %v", err)
	}

	if _, err := v.EntryByPath(MainScope, "/album/b.txt"); err != nil {
		t.Fatalf("the vault does not see its own rename: %v", err)
	}
	disk := diskCopy(t, v)
	if disk.FolderExists(MainScope, "/album") || !has(t, disk, "a.txt") {
		t.Fatal("a folder and a rename were written on the spot")
	}

	if err := v.SettleIndex(); err != nil {
		t.Fatal(err)
	}
	disk = diskCopy(t, v)
	if _, err := disk.EntryByPath(MainScope, "/album/b.txt"); err != nil {
		t.Fatalf("the rename is not on disk after the index settled: %v", err)
	}
}

func TestWriteBehindAWriteOnTheSpotCarriesWhatWasWaiting(t *testing.T) {
	v, _ := behindVault(t)

	doomed := storeNow(t, v, "doomed.txt", "x", UploadOptions{})
	if err := v.SettleIndex(); err != nil {
		t.Fatal(err)
	}
	storeNow(t, v, "waiting.txt", "y", UploadOptions{})

	// A delete is never deferred.
	if _, err := v.Delete(context.Background(), doomed.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	disk := diskCopy(t, v)
	if has(t, disk, "doomed.txt") {
		t.Fatal("the delete was deferred")
	}
	if !has(t, disk, "waiting.txt") {
		t.Fatal("the delete's write left the waiting upload behind")
	}
	if v.behind.pace.Owed() {
		t.Fatal("everything is on disk, so no second write should be coming")
	}
}

func TestWriteBehindLockingWritesWhatWasWaiting(t *testing.T) {
	v, _ := behindVault(t)

	storeNow(t, v, "before-lock.txt", "x", UploadOptions{})
	v.Lock()
	if err := v.Unlock(testPassword); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if !has(t, v, "before-lock.txt") {
		t.Fatal("a file stored just before the vault locked is gone")
	}
}

// Unlocking a vault that is already open — a second sign-in, the WebDAV
// share checking a password — reads the index back from the file.
func TestWriteBehindUnlockingAnOpenVaultKeepsWhatWasWaiting(t *testing.T) {
	v, _ := behindVault(t)

	storeNow(t, v, "kept.txt", "x", UploadOptions{})
	if err := v.Unlock(testPassword); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if !has(t, v, "kept.txt") {
		t.Fatal("a second unlock dropped the row that was waiting for its write")
	}
}

func TestWriteBehindAPasswordChangeKeepsWhatWasWaiting(t *testing.T) {
	v, _ := behindVault(t)
	ctx := context.Background()

	e := storeNow(t, v, "kept.txt", "still here", UploadOptions{})
	if _, err := v.ChangePassword(ctx, testPassword, "a different password", false); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if !has(t, v, "kept.txt") {
		t.Fatal("the password change dropped the row that was waiting for its write")
	}
	data, _, err := v.Fetch(ctx, e.ID)
	if err != nil || string(data) != "still here" {
		t.Fatalf("Fetch after the change = %q, %v", data, err)
	}
}

func TestWriteBehindAFailedWriteLosesNothingAndIsTriedAgain(t *testing.T) {
	v, _ := behindVault(t)

	// A place no file can be written: under something that is not a folder.
	blocker := filepath.Join(t.TempDir(), "not-a-folder")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	real := v.path
	v.mu.Lock()
	v.path = filepath.Join(blocker, "vault.sand")
	v.mu.Unlock()

	e := storeNow(t, v, "patient.txt", "x", UploadOptions{})
	if err := v.SettleIndex(); err == nil {
		t.Fatal("writing under a file should have failed")
	}
	// Nothing was rolled back: the file is stored and the vault says so.
	if !has(t, v, "patient.txt") {
		t.Fatal("a failed write dropped the row")
	}
	if _, _, err := v.Fetch(context.Background(), e.ID); err != nil {
		t.Fatalf("Fetch after a failed write: %v", err)
	}

	v.mu.Lock()
	v.path = real
	v.mu.Unlock()
	if err := v.SettleIndex(); err != nil {
		t.Fatalf("SettleIndex once the disk is back: %v", err)
	}
	if !has(t, diskCopy(t, v), "patient.txt") {
		t.Fatal("the row never reached the disk")
	}
}

// What the accounts hold is never ahead of the disk: a push writes first.
func TestWriteBehindAPushToTheAccountsWritesFirst(t *testing.T) {
	v, _ := newTestVault(t, 3)
	v.SetIndexWriteBehind(true)
	t.Cleanup(func() { _ = v.SettleIndex() })

	storeNow(t, v, "pushed.txt", "x", UploadOptions{})
	if _, err := v.SyncManifestBackup(context.Background(), false); err != nil {
		t.Fatalf("SyncManifestBackup: %v", err)
	}
	if !has(t, diskCopy(t, v), "pushed.txt") {
		t.Fatal("the index went to the accounts with a row the disk does not have")
	}
}

// A copy the clock calls later is taken whole. A row still waiting for its
// write has not been counted in the clock, so without a write first the other
// machine's copy would replace it.
func TestWriteBehindFoldingAnotherMachinesCopyKeepsWhatWasWaiting(t *testing.T) {
	pc, _ := newTestVaultOn(t, "pc", 3)
	pi := secondMachine(t, pc, "pi")
	pull(t, pc)
	pull(t, pi)

	pc.SetIndexWriteBehind(true)
	t.Cleanup(func() { _ = pc.SettleIndex() })

	storeNow(t, pc, "from-pc.txt", "waiting on the desk", UploadOptions{})
	storeAt(t, pi, "from-pi.txt", "stored on the shelf")

	pull(t, pc)
	got := rootNames(t, pc)
	if !equal(got, []string{"from-pc.txt", "from-pi.txt"}) {
		t.Fatalf("after folding in the pi's copy the pc lists %v", got)
	}
}
