package vault

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/archive"
)

func policyDirs(t *testing.T, v *Vault, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if err := v.Mkdir(MainScope, dir); err != nil {
			t.Fatalf("Mkdir %s: %v", dir, err)
		}
	}
}

func newPolicy(t *testing.T, v *Vault, s StoragePolicySettings) *StoragePolicy {
	t.Helper()
	p, err := v.SetStoragePolicy("", s)
	if err != nil {
		t.Fatalf("SetStoragePolicy %q: %v", s.Name, err)
	}
	return p
}

func assign(t *testing.T, v *Vault, dir, id string) {
	t.Helper()
	if err := v.AssignStoragePolicy(dir, id); err != nil {
		t.Fatalf("AssignStoragePolicy %s: %v", dir, err)
	}
}

func tryStore(t *testing.T, v *Vault, dir, name string, size int) (*Entry, error) {
	t.Helper()
	entry, _, err := v.Upload(context.Background(), MainScope, dir, name, bytes.Repeat([]byte("x"), size), UploadOptions{})
	return entry, err
}

func mustStore(t *testing.T, v *Vault, dir, name string, size int) *Entry {
	t.Helper()
	entry, err := tryStore(t, v, dir, name, size)
	if err != nil {
		t.Fatalf("Upload %s/%s: %v", dir, name, err)
	}
	return entry
}

var policyTestNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func sorted(ids []string) []string {
	out := append([]string(nil), ids...)
	sort.Strings(out)
	return out
}

func sameIDs(a, b []string) bool {
	a, b = sorted(a), sorted(b)
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestSetStoragePolicyChecksWhatItIsGiven(t *testing.T) {
	v, _ := newTestVault(t, 4)
	ids := providerIDs(t, v)
	newPolicy(t, v, StoragePolicySettings{Name: "Photos"})

	for _, tc := range []struct {
		name string
		s    StoragePolicySettings
		want string
	}{
		{"no name", StoragePolicySettings{Name: "  "}, "needs a name"},
		{"a name already taken", StoragePolicySettings{Name: "photos"}, "already a storage policy"},
		{"a negative quota", StoragePolicySettings{Name: "x", QuotaBytes: -1}, "cannot be negative"},
		{"an unknown account", StoragePolicySettings{Name: "x", Accounts: []string{"nope"}}, "no connected account"},
		{"a count that names no code", StoragePolicySettings{Name: "x", Accounts: ids[:4]}, "4"},
		{"a code of the wrong width", StoragePolicySettings{Name: "x", Accounts: ids[:3], Scheme: archive.Scheme{Data: 3, Total: 5}}, "3-of-5"},
		{"replication clouds on a policy that does not replicate", StoragePolicySettings{
			Name: "x", Replicate: on(false), ReplicaAccounts: []ReplicaAccount{{ID: ids[0], ReplicaFolder: "/tmp/r"}},
		}, "does not replicate"},
		{"a replication cloud with no folder", StoragePolicySettings{
			Name: "x", ReplicaAccounts: []ReplicaAccount{{ID: ids[0]}},
		}, "needs a replica folder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := v.SetStoragePolicy("", tc.s)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("SetStoragePolicy = %v, want an error containing %q", err, tc.want)
			}
		})
	}

	if _, err := v.SetStoragePolicy("missing", StoragePolicySettings{Name: "x"}); !errors.Is(err, ErrNoStoragePolicy) {
		t.Fatalf("editing a policy that is not there = %v, want ErrNoStoragePolicy", err)
	}
	policies, err := v.StoragePolicies()
	if err != nil || len(policies) != 1 {
		t.Fatalf("StoragePolicies = %d policies, %v; want the one that was valid", len(policies), err)
	}
}

func TestAnUploadFollowsItsFoldersPolicyClouds(t *testing.T) {
	v, _ := newTestVault(t, 6)
	ids := providerIDs(t, v)
	policyDirs(t, v, "/photos", "/photos/2024", "/photos/raw", "/docs")

	if err := v.SetDefaults(ids[0:3], archive.Scheme{}); err != nil {
		t.Fatalf("SetDefaults: %v", err)
	}
	photos := newPolicy(t, v, StoragePolicySettings{Name: "Photos", Accounts: ids[3:6]})
	plain := newPolicy(t, v, StoragePolicySettings{Name: "Nothing chosen"})
	assign(t, v, "/photos", photos.ID)
	assign(t, v, "/photos/raw", plain.ID)

	for _, tc := range []struct {
		dir  string
		want []string
		why  string
	}{
		{"/photos", ids[3:6], "the folder the policy was given to"},
		{"/photos/2024", ids[3:6], "a folder under it"},
		{"/docs", ids[0:3], "a folder with no policy keeps the vault's default"},
		{"/photos/raw", ids[0:3], "a nearer policy with no clouds of its own follows the vault, not the policy above"},
	} {
		entry := mustStore(t, v, tc.dir, "a.bin", 64)
		if got := entry.Providers(); !sameIDs(got, tc.want) {
			t.Errorf("%s (%s): stored on %v, want %v", tc.dir, tc.why, got, tc.want)
		}
	}

	// An upload that names its own clouds is still followed exactly.
	entry, _, err := v.Upload(context.Background(), MainScope, "/photos", "chosen.bin", []byte("chosen"),
		UploadOptions{Accounts: ids[0:3]})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if got := entry.Providers(); !sameIDs(got, ids[0:3]) {
		t.Errorf("an upload naming its clouds landed on %v, want %v", got, ids[0:3])
	}

	// The streaming path is the one WebDAV and the browser use.
	streamed, _, err := v.UploadStream(context.Background(), MainScope, "/photos/2024", "stream.bin",
		strings.NewReader("streamed"), UploadOptions{Overwrite: true})
	if err != nil {
		t.Fatalf("UploadStream: %v", err)
	}
	if got := streamed.Providers(); !sameIDs(got, ids[3:6]) {
		t.Errorf("a streamed upload landed on %v, want the policy's %v", got, ids[3:6])
	}

	// The listing says what an upload here will do.
	listing, err := v.List(MainScope, "/photos/2024")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	sp := listing.StoragePolicy
	if sp == nil || sp.Name != "Photos" || sp.Source != "/photos" || !sameIDs(sp.Accounts, ids[3:6]) {
		t.Errorf("listing's storage policy = %+v, want Photos from /photos on %v", sp, ids[3:6])
	}
	top, _ := v.List(MainScope, "/")
	if top.PolicyFolders["/photos"] != "Photos" {
		t.Errorf("PolicyFolders = %v, want /photos named", top.PolicyFolders)
	}
}

func TestAPolicysCodeIsTheOneAnUploadIsCutWith(t *testing.T) {
	v, _ := newTestVault(t, 5)
	ids := providerIDs(t, v)
	policyDirs(t, v, "/taxes")
	p := newPolicy(t, v, StoragePolicySettings{Name: "Wide", Accounts: ids, Scheme: archive.Scheme{Data: 3, Total: 5}})
	assign(t, v, "/taxes", p.ID)

	entry := mustStore(t, v, "/taxes", "return.pdf", 256)
	if got := entry.Scheme(); got != (archive.Scheme{Data: 3, Total: 5}) {
		t.Errorf("cut %s, want 3-of-5", got)
	}
}

func TestAPolicyFollowsItsFolderAndGoesWithIt(t *testing.T) {
	v, _ := newTestVault(t, 3)
	policyDirs(t, v, "/a", "/a/b", "/c")
	p := newPolicy(t, v, StoragePolicySettings{Name: "P", QuotaBytes: 1 << 20})
	assign(t, v, "/a/b", p.ID)

	if err := v.MoveFolder(context.Background(), MainScope, "/a", "/c/a"); err != nil {
		t.Fatalf("MoveFolder: %v", err)
	}
	if got, _ := v.FolderStoragePolicy("/c/a/b"); got == nil || got.Source != "/c/a/b" {
		t.Fatalf("after the move the policy is at %+v, want /c/a/b", got)
	}
	if got, _ := v.FolderStoragePolicy("/a/b"); got != nil {
		t.Fatalf("the old path still answers to a policy: %+v", got)
	}

	if _, err := v.Rmdir(context.Background(), MainScope, "/c/a", true, nil); err != nil {
		t.Fatalf("Rmdir: %v", err)
	}
	policies, _ := v.StoragePolicies()
	if len(policies) != 1 || len(policies[0].Folders) != 0 {
		t.Fatalf("a deleted folder is still assigned: %+v", policies)
	}

	policyDirs(t, v, "/d")
	assign(t, v, "/d", p.ID)
	if err := v.DeleteStoragePolicy(p.ID); err != nil {
		t.Fatalf("DeleteStoragePolicy: %v", err)
	}
	if got, _ := v.FolderStoragePolicy("/d"); got != nil {
		t.Fatalf("a deleted policy still reaches /d: %+v", got)
	}
}

func TestAQuotaRefusesWhatWouldNotFit(t *testing.T) {
	v, roots := newTestVault(t, 3)
	policyDirs(t, v, "/box", "/free")
	p := newPolicy(t, v, StoragePolicySettings{Name: "Small", QuotaBytes: 1000})
	assign(t, v, "/box", p.ID)

	mustStore(t, v, "/box", "a.bin", 600)
	before := objectsUnder(t, roots)

	_, err := tryStore(t, v, "/box", "b.bin", 600)
	var quota *QuotaError
	if !errors.Is(err, ErrQuotaExceeded) || !errors.As(err, &quota) {
		t.Fatalf("Upload past the quota = %v, want ErrQuotaExceeded", err)
	}
	if quota.Dir != "/box" || quota.Limit != 1000 || quota.Used != 600 || quota.Adding != 600 {
		t.Errorf("QuotaError = %+v", quota)
	}
	if after := objectsUnder(t, roots); after != before {
		t.Errorf("a refused upload left %d objects on the clouds", after-before)
	}

	// The streaming path — WebDAV's — is held to it too.
	_, _, err = v.UploadStream(context.Background(), MainScope, "/box", "c.bin",
		bytes.NewReader(make([]byte, 600)), UploadOptions{Overwrite: true})
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("UploadStream past the quota = %v, want ErrQuotaExceeded", err)
	}

	// What fits, fits; and a folder with no quota is not held to one.
	mustStore(t, v, "/box", "d.bin", 400)
	mustStore(t, v, "/free", "big.bin", 5000)

	// Replacing a file only counts what it grows by.
	if _, _, err := v.Upload(context.Background(), MainScope, "/box", "a.bin", make([]byte, 500), UploadOptions{Overwrite: true}); err != nil {
		t.Fatalf("replacing a file with a smaller one: %v", err)
	}
	if _, _, err := v.Upload(context.Background(), MainScope, "/box", "a.bin", make([]byte, 700), UploadOptions{Overwrite: true}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("replacing a file with one too large = %v, want ErrQuotaExceeded", err)
	}

	got, _ := v.FolderStoragePolicy("/box")
	if len(got.Quotas) != 1 || got.Quotas[0].Used != 900 || got.Free != 100 {
		t.Errorf("FolderStoragePolicy = %+v, want 900 used and 100 free", got)
	}
}

func TestQuotasHoldForEveryFolderAbove(t *testing.T) {
	v, _ := newTestVault(t, 3)
	policyDirs(t, v, "/team", "/team/alice", "/team/bob")
	team := newPolicy(t, v, StoragePolicySettings{Name: "Team", QuotaBytes: 1000})
	person := newPolicy(t, v, StoragePolicySettings{Name: "Person", QuotaBytes: 600})
	assign(t, v, "/team", team.ID)
	assign(t, v, "/team/alice", person.ID)
	assign(t, v, "/team/bob", person.ID)

	mustStore(t, v, "/team/alice", "a.bin", 500)

	// The child's own quota binds first.
	_, err := tryStore(t, v, "/team/alice", "b.bin", 200)
	var quota *QuotaError
	if !errors.As(err, &quota) || quota.Dir != "/team/alice" {
		t.Fatalf("past the child's quota = %v, want it refused by /team/alice", err)
	}

	// And the parent's holds for a child that has room of its own: bob has
	// used nothing of his 600, but the team has only 500 left.
	mustStore(t, v, "/team/bob", "c.bin", 400)
	_, err = tryStore(t, v, "/team/bob", "d.bin", 150)
	if !errors.As(err, &quota) || quota.Dir != "/team" {
		t.Fatalf("past the parent's quota = %v, want it refused by /team", err)
	}

	// What a folder is told is the tightest of them.
	got, _ := v.FolderStoragePolicy("/team/bob")
	if len(got.Quotas) != 2 || got.Quotas[0].Dir != "/team/bob" || got.Quotas[1].Dir != "/team" {
		t.Fatalf("Quotas = %+v, want /team/bob then /team", got.Quotas)
	}
	if got.Free != 100 {
		t.Errorf("Free = %d, want the parent's 100, not the child's 200", got.Free)
	}
}

func TestAQuotaCannotBeLargerThanOneEnclosingIt(t *testing.T) {
	v, _ := newTestVault(t, 3)
	policyDirs(t, v, "/a", "/a/b", "/a/b/c", "/z")
	small := newPolicy(t, v, StoragePolicySettings{Name: "Small", QuotaBytes: 100})
	large := newPolicy(t, v, StoragePolicySettings{Name: "Large", QuotaBytes: 500})
	none := newPolicy(t, v, StoragePolicySettings{Name: "None"})

	// A child given more than its parent allows.
	assign(t, v, "/a", small.ID)
	if err := v.AssignStoragePolicy("/a/b/c", large.ID); err == nil || !strings.Contains(err.Error(), "cannot be larger") {
		t.Fatalf("a child quota above its parent's = %v, want it refused", err)
	}
	// The same policy on both, and a policy with no quota, are fine.
	assign(t, v, "/a/b", small.ID)
	assign(t, v, "/a/b/c", none.ID)
	assign(t, v, "/a/b", "")
	assign(t, v, "/a/b/c", "")

	// A parent given less than a child already has.
	assign(t, v, "/a", "")
	assign(t, v, "/a/b/c", large.ID)
	if err := v.AssignStoragePolicy("/a", small.ID); err == nil || !strings.Contains(err.Error(), "cannot be larger") {
		t.Fatalf("a parent quota below a child's = %v, want it refused", err)
	}
	if got, _ := v.FolderStoragePolicy("/a"); got != nil {
		t.Fatalf("a refused assignment was kept: %+v", got)
	}

	// Editing a policy is held to the folders it is already on.
	assign(t, v, "/a", large.ID)
	if _, err := v.SetStoragePolicy(none.ID, StoragePolicySettings{Name: "None"}); err != nil {
		t.Fatalf("an edit that changes nothing: %v", err)
	}
	assign(t, v, "/a/b/c", "")
	assign(t, v, "/a/b", small.ID)
	if _, err := v.SetStoragePolicy(small.ID, StoragePolicySettings{Name: "Small", QuotaBytes: 900}); err == nil || !strings.Contains(err.Error(), "cannot be larger") {
		t.Fatalf("raising a child's policy past its parent's = %v, want it refused", err)
	}
	policies, _ := v.StoragePolicies()
	for _, p := range policies {
		if p.Name == "Small" && p.QuotaBytes != 100 {
			t.Fatalf("a refused edit was kept: quota %d", p.QuotaBytes)
		}
	}

	// And so is moving a folder under a tighter one.
	assign(t, v, "/z", small.ID)
	assign(t, v, "/a/b", "")
	assign(t, v, "/a/b/c", large.ID)
	if err := v.MoveFolder(context.Background(), MainScope, "/a/b", "/z/b"); err == nil || !strings.Contains(err.Error(), "cannot be larger") {
		t.Fatalf("moving a 500-byte quota under a 100-byte one = %v, want it refused", err)
	}
	if got, _ := v.FolderStoragePolicy("/a/b/c"); got == nil || got.Source != "/a/b/c" {
		t.Fatalf("a refused move disturbed the tree: %+v", got)
	}
}

func TestMovesAreHeldToTheQuotaTheyArriveUnder(t *testing.T) {
	v, _ := newTestVault(t, 3)
	ctx := context.Background()
	policyDirs(t, v, "/box", "/box/in", "/out", "/out/tree")
	p := newPolicy(t, v, StoragePolicySettings{Name: "Small", QuotaBytes: 1000})
	assign(t, v, "/box", p.ID)

	inside := mustStore(t, v, "/box", "inside.bin", 700)
	big := mustStore(t, v, "/out", "big.bin", 400)
	small := mustStore(t, v, "/out", "small.bin", 200)
	mustStore(t, v, "/out/tree", "leaf.bin", 400)

	// Within the quota'd folder a move adds nothing, however full it is.
	if _, err := v.Move(ctx, inside.ID, "/box/in", ""); err != nil {
		t.Fatalf("a move within the folder: %v", err)
	}
	if _, err := v.Move(ctx, big.ID, "/box", ""); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("moving 400 bytes into 300 of room = %v, want ErrQuotaExceeded", err)
	}
	if err := v.MoveFolder(ctx, MainScope, "/out/tree", "/box/tree"); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("moving a 400-byte folder into 300 of room = %v, want ErrQuotaExceeded", err)
	}

	// A batch is counted as it goes: the first fits, the second no longer does.
	other := mustStore(t, v, "/out", "other.bin", 200)
	report, err := v.MoveMany(ctx, []MoveOrder{{ID: small.ID, Dir: "/box"}, {ID: other.ID, Dir: "/box"}})
	if err != nil {
		t.Fatalf("MoveMany: %v", err)
	}
	if report.Moved != 1 || len(report.Refused) != 1 || !strings.Contains(report.Refused[0], "other.bin") {
		t.Fatalf("MoveMany = %+v, want one moved and other.bin refused", report)
	}

	// Moving out makes room.
	if _, err := v.Move(ctx, inside.ID, "/out", ""); err != nil {
		t.Fatalf("moving out: %v", err)
	}
	if _, err := v.Move(ctx, big.ID, "/box", ""); err != nil {
		t.Fatalf("moving in once there is room: %v", err)
	}
}

func TestAPolicyDecidesWhetherAFolderReplicates(t *testing.T) {
	v, _, _ := replicaVault(t, 3, 3, archive.Scheme{})
	policyDirs(t, v, "/keep", "/keep/skip", "/keep/own", "/plain")
	yes := newPolicy(t, v, StoragePolicySettings{Name: "Replicated", Replicate: on(true)})
	no := newPolicy(t, v, StoragePolicySettings{Name: "Not replicated", Replicate: on(false)})
	assign(t, v, "/keep", yes.ID)
	assign(t, v, "/keep/skip", no.ID)
	assign(t, v, "/keep/own", no.ID)
	// A folder's own setting stands over its policy's.
	if err := v.SetReplicate("/keep/own", on(true)); err != nil {
		t.Fatalf("SetReplicate: %v", err)
	}

	kept := mustStore(t, v, "/keep", "a.bin", 3000)
	skipped := mustStore(t, v, "/keep/skip", "b.bin", 3000)
	own := mustStore(t, v, "/keep/own", "c.bin", 3000)
	plain := mustStore(t, v, "/plain", "d.bin", 3000)

	if made := replicate(t, v); made != 2 {
		t.Fatalf("replicated %d files, want 2", made)
	}
	for _, tc := range []struct {
		e    *Entry
		want bool
	}{{kept, true}, {skipped, false}, {own, true}, {plain, false}} {
		got := v.manifest.ByID(tc.e.ID).Replica != nil
		if got != tc.want {
			t.Errorf("%s: replicated = %v, want %v", tc.e.Path(), got, tc.want)
		}
	}

	listing, _ := v.List(MainScope, "/keep")
	if !listing.Replicate.Enabled || listing.Replicate.Policy != "Replicated" || listing.Replicate.Source != "/keep" {
		t.Errorf("listing's Replicate = %+v, want it on by the policy at /keep", listing.Replicate)
	}
}

func TestAPolicysReplicationCloudsStandInForTheVaults(t *testing.T) {
	// Four accounts, each with a replica folder; the vault replicates to the
	// first three, cut 2-of-3.
	v, _, replicaRoots := replicaVault(t, 4, 3, archive.Scheme{})
	ids := providerIDs(t, v)
	policyDirs(t, v, "/cold", "/warm")
	if err := v.SetReplicate("/", on(true)); err != nil {
		t.Fatalf("SetReplicate: %v", err)
	}

	// The fourth has no replica folder yet, so the policy has to name one;
	// a cloud that has one already would not.
	cold := newPolicy(t, v, StoragePolicySettings{
		Name:            "Cold",
		ReplicaAccounts: []ReplicaAccount{{ID: ids[3], ReplicaFolder: replicaRoots[3]}},
	})
	assign(t, v, "/cold", cold.ID)

	frozen := mustStore(t, v, "/cold", "a.bin", 3000)
	warm := mustStore(t, v, "/warm", "b.bin", 3000)
	if made := replicate(t, v); made != 2 {
		t.Fatalf("replicated %d files, want 2", made)
	}

	r := v.manifest.ByID(frozen.ID).Replica
	if r == nil || !r.Scheme().IsWholeCopy() || len(r.Shards) != 1 || r.Shards[0].ProviderID != ids[3] {
		t.Fatalf("the policy's replica = %+v, want a whole copy on %s", r, ids[3])
	}
	r = v.manifest.ByID(warm.ID).Replica
	if r == nil || r.TotalShards != 3 {
		t.Fatalf("the vault's replica = %+v, want 2-of-3", r)
	}
	for _, s := range r.Shards {
		if s.ProviderID == ids[3] {
			t.Fatalf("a file outside the policy has a replica shard on the policy's cloud")
		}
	}
	if got, err := readFrom(t, v, frozen.ID, ReadReplica); err != nil || len(got) != 3000 {
		t.Fatalf("reading the policy's replica: %d bytes, %v", len(got), err)
	}

	status, err := v.ReplicationStatus(policyTestNow)
	if err != nil || status.Replicated != 2 || status.Pending != 0 {
		t.Fatalf("status = %d replicated, %d pending, %v; want 2 and 0", status.Replicated, status.Pending, err)
	}

	// Taking the policy away brings the replica round to the vault's clouds.
	assign(t, v, "/cold", "")
	if made := replicate(t, v); made != 1 {
		t.Fatalf("after unassigning, %d replicas were made again, want 1", made)
	}
	if r := v.manifest.ByID(frozen.ID).Replica; r == nil || r.TotalShards != 3 {
		t.Fatalf("the replica after unassigning = %+v, want 2-of-3", r)
	}
	if n := sandObjectsIn(t, replicaRoots[3]); n != 0 {
		t.Errorf("%d objects of the old replica were left on the policy's cloud", n)
	}
}

func TestDisconnectingAnAccountTakesItOutOfPolicies(t *testing.T) {
	v, _, replicaRoots := replicaVault(t, 5, 3, archive.Scheme{})
	ids := providerIDs(t, v)
	p := newPolicy(t, v, StoragePolicySettings{
		Name:            "P",
		Accounts:        ids[2:5],
		ReplicaAccounts: []ReplicaAccount{{ID: ids[4], ReplicaFolder: replicaRoots[4]}},
	})

	if err := v.RemoveProvider(ids[4], true); err != nil {
		t.Fatalf("RemoveProvider: %v", err)
	}
	policies, _ := v.StoragePolicies()
	got := policies[0]
	if got.ID != p.ID || !sameIDs(got.Accounts, ids[2:4]) {
		t.Errorf("default clouds = %v, want the two that are left", got.Accounts)
	}
	if len(got.ReplicaAccounts) != 0 || got.ReplicaTotalShards != 0 {
		t.Errorf("replication clouds = %v, want them dropped", got.ReplicaAccounts)
	}
}

func TestPoliciesMergeByWhicheverWasSetLater(t *testing.T) {
	older := &StoragePolicy{ID: "a", Name: "old", UpdatedAt: policyTestNow}
	newer := &StoragePolicy{ID: "a", Name: "new", UpdatedAt: policyTestNow.Add(1)}
	only := &StoragePolicy{ID: "b", Name: "only"}

	got := mergeStoragePolicies(map[string]*StoragePolicy{"a": older}, map[string]*StoragePolicy{"a": newer, "b": only})
	if got["a"].Name != "new" || got["b"] == nil {
		t.Fatalf("merge = %+v", got)
	}
	got = mergeStoragePolicies(map[string]*StoragePolicy{"a": newer}, map[string]*StoragePolicy{"a": older})
	if got["a"].Name != "new" {
		t.Fatalf("merge the other way round = %+v", got)
	}

	m := newManifest()
	m.StoragePolicies = got
	m.FolderPolicies = map[string]string{"/x": "a", "/y": "gone"}
	m.pruneFolderPolicies()
	if len(m.FolderPolicies) != 1 || m.FolderPolicies["/x"] != "a" {
		t.Fatalf("pruned assignments = %v", m.FolderPolicies)
	}
}

func TestRecoveredPoliciesNameTheReconnectedAccounts(t *testing.T) {
	policies := map[string]*StoragePolicy{"p": {
		ID: "p", Name: "P", Accounts: []string{"old1", "old2", "old3"}, QuotaBytes: 5,
		Replicate: on(true), ReplicaAccounts: []string{"old1"}, ReplicaDataShards: 1, ReplicaTotalShards: 1,
	}}
	remap := map[string]string{"old1": "new1", "old2": "new2", "old3": "new3"}
	got := recoveredStoragePolicies(policies, func(old string) (string, bool) { id, ok := remap[old]; return id, ok })["p"]
	if !sameIDs(got.Accounts, []string{"new1", "new2", "new3"}) || got.QuotaBytes != 5 || got.Replicate == nil {
		t.Fatalf("recovered = %+v", got)
	}
	if len(got.ReplicaAccounts) != 0 {
		t.Fatalf("replication clouds were carried: %v", got.ReplicaAccounts)
	}
	if len(policies["p"].ReplicaAccounts) != 1 {
		t.Fatalf("the snapshot's own policy was changed")
	}
}
