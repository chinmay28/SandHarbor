package vault

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/crypto"
)

// A snapshot big enough to tell the two forms apart, and a key to seal it.
func formFixture(t *testing.T, rows int) (*Snapshot, kdfParams, []byte) {
	t.Helper()
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		t.Fatalf("rand: %v", err)
	}
	kdf := kdfParams{Salt: base64.StdEncoding.EncodeToString(salt), Time: 1, Memory: 8 * 1024, Threads: 1}
	params, _, err := kdf.toArgon2()
	if err != nil {
		t.Fatalf("toArgon2: %v", err)
	}
	key := crypto.DeriveKey(testPassword, salt, params)
	t.Cleanup(func() { crypto.ZeroBytes(key) })

	manifest := newManifest()
	manifest.Folders = []string{"/pics"}
	for i := 0; i < rows; i++ {
		manifest.Entries = append(manifest.Entries, &Entry{
			ID:   fmt.Sprintf("id-%06d", i),
			Dir:  "/pics",
			Name: fmt.Sprintf("IMG_%06d.jpg", i),
			Size: int64(1_000_000 + i),
		})
	}
	return &Snapshot{
		Version:   snapshotVersion,
		CreatedAt: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC),
		Policy:    PolicyStrict,
		Manifest:  manifest,
	}, kdf, key
}

// formOf is the form a copy says it is in, read the way any build reads it:
// from the envelope, which is in the clear.
func formOf(t *testing.T, blob []byte) int {
	t.Helper()
	var b Backup
	if err := json.Unmarshal(blob, &b); err != nil {
		t.Fatalf("not an envelope: %v", err)
	}
	if b.Magic != backupMagic {
		t.Fatalf("magic = %q", b.Magic)
	}
	return b.Version
}

func accountCopy(t *testing.T, root string) []byte {
	t.Helper()
	blob, err := os.ReadFile(filepath.Join(root, BackupKey))
	if err != nil {
		t.Fatalf("reading the account's copy of the index: %v", err)
	}
	return blob
}

func TestBothFormsOpenWithThePasswordAndWithTheKey(t *testing.T) {
	snapshot, kdf, key := formFixture(t, 300)

	for _, form := range []int{backupVersionPlain, backupVersionCompressed} {
		blob, err := sealBackup(snapshot, kdf, key, form)
		if err != nil {
			t.Fatalf("form %d: sealBackup: %v", form, err)
		}
		if got := formOf(t, blob); got != form {
			t.Fatalf("form %d: the envelope says version %d", form, got)
		}

		byPassword, err := OpenBackup(blob, testPassword)
		if err != nil {
			t.Fatalf("form %d: OpenBackup: %v", form, err)
		}
		byKey, err := openBackupWithKey(blob, key)
		if err != nil {
			t.Fatalf("form %d: openBackupWithKey: %v", form, err)
		}
		for how, got := range map[string]*Snapshot{"password": byPassword, "key": byKey} {
			if len(got.Manifest.Entries) != 300 || got.Manifest.Entries[299].Name != "IMG_000299.jpg" {
				t.Errorf("form %d by %s: %d rows came back, want the 300 that went in",
					form, how, len(got.Manifest.Entries))
			}
			if !got.CreatedAt.Equal(snapshot.CreatedAt) || got.Policy != snapshot.Policy {
				t.Errorf("form %d by %s: the snapshot's own fields did not survive", form, how)
			}
		}

		if _, err := OpenBackup(blob, "not the password"); err != ErrWrongPassword {
			t.Errorf("form %d: a wrong password = %v, want ErrWrongPassword", form, err)
		}
	}
}

func TestCompressedFormIsTheSmallerOne(t *testing.T) {
	snapshot, kdf, key := formFixture(t, 2000)

	plain, err := sealBackup(snapshot, kdf, key, backupVersionPlain)
	if err != nil {
		t.Fatalf("sealBackup: %v", err)
	}
	packed, err := sealBackup(snapshot, kdf, key, backupVersionCompressed)
	if err != nil {
		t.Fatalf("sealBackup: %v", err)
	}
	if len(packed)*3 > len(plain) {
		t.Fatalf("compressed copy is %d bytes against %d plain: less than a third was expected of an index",
			len(packed), len(plain))
	}
}

// What a build from before the compressed form does with a copy, which is the
// contract the plain form has to keep: open the payload and read it as JSON.
func TestPlainFormIsWhatAnOlderBuildReads(t *testing.T) {
	snapshot, kdf, key := formFixture(t, 50)
	blob, err := sealBackup(snapshot, kdf, key, backupVersionPlain)
	if err != nil {
		t.Fatalf("sealBackup: %v", err)
	}

	var b Backup
	if err := json.Unmarshal(blob, &b); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if b.Version != 1 {
		t.Fatalf("the plain form is version %d; an older build reads only 1", b.Version)
	}
	got := &Snapshot{}
	if err := openJSON(key, b.Payload, got); err != nil {
		t.Fatalf("the plain form's payload is not sealed JSON: %v", err)
	}
	if len(got.Manifest.Entries) != 50 {
		t.Fatalf("%d rows came back, want 50", len(got.Manifest.Entries))
	}
}

func TestAFormThisBuildDoesNotKnowIsRefusedByName(t *testing.T) {
	snapshot, kdf, key := formFixture(t, 3)
	blob, err := sealBackup(snapshot, kdf, key, backupVersion)
	if err != nil {
		t.Fatalf("sealBackup: %v", err)
	}

	for _, version := range []int{0, backupVersion + 1} {
		var b Backup
		if err := json.Unmarshal(blob, &b); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		b.Version = version
		odd, err := json.Marshal(&b)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		for how, open := range map[string]func() error{
			"password": func() error { _, err := OpenBackup(odd, testPassword); return err },
			"key":      func() error { _, err := openBackupWithKey(odd, key); return err },
		} {
			err := open()
			if err == nil || !strings.Contains(err.Error(), "unsupported manifest backup version") {
				t.Errorf("version %d by %s = %v, want it refused as an unsupported version", version, how, err)
			}
		}
	}

	if _, err := sealBackup(snapshot, kdf, key, backupVersion+1); err == nil {
		t.Error("sealBackup wrote a form this build cannot read back")
	}
}

// ---------------------------------------------------------------------------
// Which form a vault writes
// ---------------------------------------------------------------------------

func TestAVaultOnOneMachineWritesTheCompressedForm(t *testing.T) {
	v, roots := newTestVault(t, 3)
	storeAt(t, v, "a.txt", "one")

	for _, root := range roots {
		blob := accountCopy(t, root)
		if got := formOf(t, blob); got != backupVersionCompressed {
			t.Fatalf("the copy on %s is in form %d, want the compressed one", filepath.Base(root), got)
		}
		snapshot, err := OpenBackup(blob, testPassword)
		if err != nil {
			t.Fatalf("OpenBackup: %v", err)
		}
		if len(snapshot.Manifest.Entries) != 1 || snapshot.Manifest.Entries[0].Name != "a.txt" {
			t.Fatalf("the copy on %s does not list the file", filepath.Base(root))
		}
	}
}

// A machine that has not said what it reads — its row was written by a build
// from before the field — is one that would refuse the compressed form, and
// then not learn what this machine stored. The plain form is written until it
// says otherwise.
func TestThePlainFormIsWrittenWhileAnyMachineMayNotReadTheOther(t *testing.T) {
	v, roots := newTestVault(t, 3)
	storeAt(t, v, "a.txt", "one")

	older := func(reads int) {
		v.mu.Lock()
		v.manifest.Instances["study-pc"] = &Instance{
			Name: "study-pc", LastSeen: time.Now().Add(-time.Hour), IndexCopy: reads,
		}
		v.mu.Unlock()
	}

	older(0)
	storeAt(t, v, "b.txt", "two")
	if got := formOf(t, accountCopy(t, roots[0])); got != backupVersionPlain {
		t.Fatalf("with a machine that has not said what it reads, the copy is in form %d, want plain", got)
	}

	older(backupVersionPlain)
	storeAt(t, v, "c.txt", "three")
	if got := formOf(t, accountCopy(t, roots[0])); got != backupVersionPlain {
		t.Fatalf("with a machine that reads only the plain form, the copy is in form %d", got)
	}

	// The machine is updated and says so the next time it writes the index.
	older(backupVersionCompressed)
	storeAt(t, v, "d.txt", "four")
	if got := formOf(t, accountCopy(t, roots[0])); got != backupVersionCompressed {
		t.Fatalf("with every machine reading the compressed form, the copy is in form %d", got)
	}

	// A machine from a later build that reads forms this one has not heard
	// of still reads this one's.
	older(backupVersion + 5)
	storeAt(t, v, "e.txt", "five")
	if got := formOf(t, accountCopy(t, roots[0])); got != backupVersion {
		t.Fatalf("beside a newer machine the copy is in form %d, want this build's newest, %d", got, backupVersion)
	}
}

func TestEveryIndexWriteSaysWhatThisMachineReads(t *testing.T) {
	v, _ := newTestVaultOn(t, "desk", 3)
	storeAt(t, v, "a.txt", "one")

	v.mu.RLock()
	own := v.manifest.Instances["desk"]
	v.mu.RUnlock()
	if own == nil || own.IndexCopy != backupVersion {
		t.Fatalf("this machine's row in the register = %+v, want index_copy %d", own, backupVersion)
	}
}

// Two machines on this build end up exchanging the compressed form, having
// started — as a second machine does — with the first not yet knowing what
// the second reads.
func TestTwoMachinesSettleOnTheCompressedForm(t *testing.T) {
	desk, roots := newTestVaultOn(t, "desk", 3)
	storeAt(t, desk, "from-desk.txt", "desk")
	laptop := secondMachine(t, desk, "laptop")

	storeAt(t, laptop, "from-laptop.txt", "laptop")
	pull(t, desk)
	storeAt(t, desk, "again.txt", "desk")
	pull(t, laptop)

	if got := formOf(t, accountCopy(t, roots[0])); got != backupVersionCompressed {
		t.Fatalf("two machines that both read the compressed form exchange form %d", got)
	}
	want := []string{"again.txt", "from-desk.txt", "from-laptop.txt"}
	if got := rootNames(t, laptop); !equal(got, want) {
		t.Fatalf("laptop lists %v, want %v", got, want)
	}
	if got := rootNames(t, desk); !equal(got, want) {
		t.Fatalf("desk lists %v, want %v", got, want)
	}
}
