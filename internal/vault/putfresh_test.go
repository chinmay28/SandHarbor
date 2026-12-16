package vault

import (
	"bytes"
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/chinmay28/SandHarbor/internal/provider"
)

// waysIn records which of an account's two doors each object came through.
type waysIn struct {
	mu      sync.Mutex
	objects map[string][]byte
	put     []string
	fresh   []string
}

// freshAccount is an in-memory account with a short way in for new names.
type freshAccount struct {
	pacedAccount
	ways *waysIn
}

func (p *freshAccount) Put(ctx context.Context, key string, data []byte) error {
	p.ways.mu.Lock()
	p.ways.put = append(p.ways.put, key)
	p.ways.mu.Unlock()
	return p.pacedAccount.Put(ctx, key, data)
}

func (p *freshAccount) PutFresh(ctx context.Context, key string, data []byte) error {
	p.ways.mu.Lock()
	p.ways.fresh = append(p.ways.fresh, key)
	p.ways.mu.Unlock()
	return p.pacedAccount.Put(ctx, key, data)
}

// A part of a file being stored goes to its account as a fresh name — the
// archive ID in front of it was minted for this upload — and nothing else
// does: the copy of the index is written over the last one every time, and
// has to go the ordinary way.
func TestPartsOfANewFileAreStoredAsFreshNames(t *testing.T) {
	ways := &waysIn{}
	store := &pacedAccounts{objects: map[string][]byte{}, flying: map[string]int{}, beside: map[string]map[string]bool{}}
	kind := provider.Kind("fresh-" + t.Name())
	provider.Register(provider.Spec{
		Kind:        kind,
		Label:       "Fresh",
		Description: "An account that notes how each object arrived, for tests.",
		Fields:      []provider.FieldSpec{{Key: "name", Label: "Name"}},
	}, func(cfg provider.Config) (provider.Provider, error) {
		return &freshAccount{pacedAccount: pacedAccount{cfg: cfg, store: store}, ways: ways}, nil
	})

	v, err := Open(filepath.Join(t.TempDir(), "vault.sand"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := v.Init(testPassword, PolicyStrict); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(v.AwaitReadHistory)
	t.Cleanup(v.AwaitBackupSync)
	ctx := context.Background()
	for _, name := range []string{"a", "b", "c"} {
		if _, err := v.AddProvider(ctx, provider.Config{
			Kind: kind, Name: "fresh-" + name, Options: map[string]string{"name": name},
		}); err != nil {
			t.Fatalf("AddProvider %s: %v", name, err)
		}
	}

	payload := bytes.Repeat([]byte("a part of a file "), 4096)
	entry, _, err := v.Upload(ctx, MainScope, "", "new.bin", payload, UploadOptions{})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if _, err := v.SyncManifestBackup(ctx, true); err != nil {
		t.Fatalf("SyncManifestBackup: %v", err)
	}

	ways.mu.Lock()
	defer ways.mu.Unlock()
	if len(ways.fresh) == 0 {
		t.Fatal("no part of the file was stored as a fresh name")
	}
	for _, key := range ways.fresh {
		if id, part := archiveOf(key); !part || id != entry.ArchiveID {
			t.Errorf("%s went in as a fresh name, and is not a part of the file just stored", key)
		}
	}
	for _, key := range ways.put {
		if _, part := archiveOf(key); part {
			t.Errorf("part %s went the ordinary way, with the look for an old copy", key)
		}
	}
	wrote := false
	for _, key := range ways.put {
		wrote = wrote || key == BackupKey
	}
	if !wrote {
		t.Errorf("the copy of the index was not written the ordinary way: put = %v", ways.put)
	}

	got, _, err := v.Fetch(ctx, entry.ID)
	if err != nil || !bytes.Equal(got, payload) {
		t.Errorf("the file does not read back: %d bytes, %v", len(got), err)
	}
}
