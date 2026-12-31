package vault

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/archive"
)

// checkOf is the precheck's line for one part of the policy.
func checkOf(t *testing.T, e *PolicyEnforcement, part string) EnforcementCheck {
	t.Helper()
	for _, c := range e.Checks {
		if c.Part == part {
			return c
		}
	}
	t.Fatalf("the precheck has no %s line: %+v", part, e.Checks)
	return EnforcementCheck{}
}

func precheck(t *testing.T, v *Vault, dir string) *PolicyEnforcement {
	t.Helper()
	e, err := v.PlanStoragePolicyEnforcement(dir)
	if err != nil {
		t.Fatalf("PlanStoragePolicyEnforcement %s: %v", dir, err)
	}
	return e
}

// shardAccounts is the accounts a stored file's parts are on.
func shardAccounts(t *testing.T, v *Vault, id string) []string {
	t.Helper()
	v.mu.RLock()
	defer v.mu.RUnlock()
	e := v.manifest.ByID(id)
	if e == nil {
		t.Fatalf("no entry %s", id)
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range e.Shards {
		if !seen[s.ProviderID] {
			seen[s.ProviderID] = true
			out = append(out, s.ProviderID)
		}
	}
	return out
}

func TestEnforcingAPolicyMovesWhatWasAlreadyThere(t *testing.T) {
	v, _ := newTestVault(t, 6)
	ids := providerIDs(t, v)
	policyDirs(t, v, "/photos", "/photos/raw", "/other")
	if err := v.SetDefaults(ids[:3], archive.Scheme{}); err != nil {
		t.Fatalf("SetDefaults: %v", err)
	}

	// Stored before the folder had a policy, so on the vault's default clouds.
	a := mustStore(t, v, "/photos", "a.jpg", 2000)
	b := mustStore(t, v, "/photos/raw", "b.raw", 3000)
	c := mustStore(t, v, "/other", "c.txt", 1000)
	if !sameIDs(shardAccounts(t, v, a.ID), ids[:3]) {
		t.Fatalf("a.jpg started on %v, want the default clouds", shardAccounts(t, v, a.ID))
	}

	p := newPolicy(t, v, StoragePolicySettings{Name: "Photos", Accounts: ids[3:6]})
	assign(t, v, "/photos", p.ID)

	e := precheck(t, v, "/photos")
	if !e.Possible || e.Blocked || e.Reason != "" {
		t.Fatalf("precheck = %+v, want possible", e)
	}
	if e.Files != 2 || e.Moving != 2 || e.Bytes <= 0 {
		t.Errorf("precheck counts = %d files, %d moving, %d bytes", e.Files, e.Moving, e.Bytes)
	}
	if c := checkOf(t, e, EnforcePartClouds); c.State != EnforceToDo || !strings.Contains(c.Detail, "2 of 2 files move") {
		t.Errorf("clouds line = %+v", c)
	}

	report, err := v.EnforceStoragePolicy(context.Background(), "/photos", nil)
	if err != nil {
		t.Fatalf("EnforceStoragePolicy: %v", err)
	}
	if !report.Done() || report.Relocated != 2 {
		t.Errorf("report = %+v", report)
	}
	for _, id := range []string{a.ID, b.ID} {
		if got := shardAccounts(t, v, id); !sameIDs(got, ids[3:6]) {
			t.Errorf("after enforcing, %s is on %v, want the policy's clouds", id, got)
		}
	}
	if got := shardAccounts(t, v, c.ID); !sameIDs(got, ids[:3]) {
		t.Errorf("a file outside the folder moved to %v", got)
	}

	// Asked again there is nothing to do, and the run says so rather than
	// starting.
	e = precheck(t, v, "/photos")
	if e.Possible || e.Blocked || !strings.HasPrefix(e.Reason, "Nothing to do") {
		t.Errorf("precheck after enforcing = %+v", e)
	}
	_, err = v.EnforceStoragePolicy(context.Background(), "/photos", nil)
	var refused *EnforcementError
	if !errors.Is(err, ErrCannotEnforce) || !errors.As(err, &refused) || err.Error() != e.Reason {
		t.Errorf("enforcing with nothing to do = %v, want the precheck's reason", err)
	}
}

func TestEnforcingLeavesAFolderWithItsOwnPolicyAlone(t *testing.T) {
	v, _ := newTestVault(t, 6)
	ids := providerIDs(t, v)
	policyDirs(t, v, "/photos", "/photos/raw")
	if err := v.SetDefaults(ids[:3], archive.Scheme{}); err != nil {
		t.Fatalf("SetDefaults: %v", err)
	}
	a := mustStore(t, v, "/photos", "a.jpg", 2000)
	b := mustStore(t, v, "/photos/raw", "b.raw", 3000)

	outer := newPolicy(t, v, StoragePolicySettings{Name: "Photos", Accounts: ids[3:6]})
	inner := newPolicy(t, v, StoragePolicySettings{Name: "Raw", QuotaBytes: 1 << 20})
	assign(t, v, "/photos", outer.ID)
	assign(t, v, "/photos/raw", inner.ID)

	e := precheck(t, v, "/photos")
	if e.Files != 1 || len(e.LeftOut) != 1 || e.LeftOut[0] != "/photos/raw" {
		t.Fatalf("precheck = %d files, left out %v", e.Files, e.LeftOut)
	}
	if _, err := v.EnforceStoragePolicy(context.Background(), "/photos", nil); err != nil {
		t.Fatalf("EnforceStoragePolicy: %v", err)
	}
	if got := shardAccounts(t, v, a.ID); !sameIDs(got, ids[3:6]) {
		t.Errorf("a.jpg is on %v, want the policy's clouds", got)
	}
	if got := shardAccounts(t, v, b.ID); !sameIDs(got, ids[:3]) {
		t.Errorf("a file under a folder with its own policy moved to %v", got)
	}
}

func TestThePrecheckSaysWhyAPolicyCannotBeEnforced(t *testing.T) {
	v, _ := newTestVault(t, 6)
	ids := providerIDs(t, v)
	policyDirs(t, v, "/a", "/b", "/c", "/none")
	mustStore(t, v, "/a", "one", 4000)
	mustStore(t, v, "/b", "one", 4000)
	mustStore(t, v, "/c", "one", 4000)

	// Not a question that can be asked.
	if _, err := v.PlanStoragePolicyEnforcement("/none"); !errors.Is(err, ErrNoStoragePolicy) {
		t.Errorf("a folder with no policy = %v, want ErrNoStoragePolicy", err)
	}
	if _, err := v.PlanStoragePolicyEnforcement("/nowhere"); err == nil {
		t.Error("a folder that is not there was prechecked")
	}

	// A policy with no clouds has nothing to move, and its quota — already
	// passed — is not something enforcing can put right.
	quota := newPolicy(t, v, StoragePolicySettings{Name: "Small", QuotaBytes: 1000})
	assign(t, v, "/a", quota.ID)
	e := precheck(t, v, "/a")
	if e.Possible || !e.Blocked || !strings.Contains(e.Reason, "over its") {
		t.Errorf("over quota: %+v", e)
	}
	if c := checkOf(t, e, EnforcePartClouds); c.State != EnforceInLine || !strings.Contains(c.Detail, "names no default clouds") {
		t.Errorf("clouds line = %+v", c)
	}
	if c := checkOf(t, e, EnforcePartQuota); c.State != EnforceBlocked {
		t.Errorf("quota line = %+v", c)
	}

	// A policy that replicates, in a vault with no replication set up.
	rep := newPolicy(t, v, StoragePolicySettings{Name: "Copies", Replicate: on(true)})
	assign(t, v, "/b", rep.ID)
	e = precheck(t, v, "/b")
	if e.Possible || !e.Blocked || !strings.Contains(e.Reason, "Replication is not set up") {
		t.Errorf("no replication: %+v", e)
	}

	// A policy naming a cloud this machine does not have connected, as a
	// merge from another machine can leave.
	clouds := newPolicy(t, v, StoragePolicySettings{Name: "Elsewhere", Accounts: ids[3:6]})
	assign(t, v, "/c", clouds.ID)
	v.mu.Lock()
	v.manifest.StoragePolicies[clouds.ID].Accounts[0] = "not-connected"
	v.mu.Unlock()
	e = precheck(t, v, "/c")
	if e.Possible || !e.Blocked || !strings.Contains(e.Reason, "1 of the 3 default clouds") {
		t.Errorf("a cloud not connected: %+v", e)
	}
	_, err := v.EnforceStoragePolicy(context.Background(), "/c", nil)
	if !errors.Is(err, ErrCannotEnforce) || err.Error() != e.Reason {
		t.Errorf("enforcing it = %v, want the precheck's reason", err)
	}
}

// replicaArchiveOf is the archive ID of a file's replica, or "" with none: a
// replica made again has a new one, so it says whether one was.
func replicaArchiveOf(t *testing.T, v *Vault, id string) string {
	t.Helper()
	v.mu.RLock()
	defer v.mu.RUnlock()
	e := v.manifest.ByID(id)
	if e == nil || e.Replica == nil {
		return ""
	}
	return e.Replica.ArchiveID
}

// replicatedDocs is a vault whose /docs replicates by policy to one cloud,
// holding files of the sizes given.
func replicatedDocs(t *testing.T, sizes ...int) (*Vault, []*Entry, ReplicationSettings) {
	t.Helper()
	v, _ := newTestVault(t, 4)
	ids := providerIDs(t, v)
	policyDirs(t, v, "/docs")
	settings := ReplicationSettings{Accounts: []ReplicaAccount{{ID: ids[3], ReplicaFolder: t.TempDir()}}}
	if err := v.SetReplication(settings); err != nil {
		t.Fatalf("SetReplication: %v", err)
	}
	p := newPolicy(t, v, StoragePolicySettings{Name: "Copies", Replicate: on(true)})
	assign(t, v, "/docs", p.ID)
	var files []*Entry
	for i, size := range sizes {
		files = append(files, mustStore(t, v, "/docs", string(rune('a'+i)), size))
	}
	return v, files, settings
}

func TestEnforcingMakesTheReplicasThatAreMissingAndNoOthers(t *testing.T) {
	v, files, _ := replicatedDocs(t, 1000, 2000, 3000)
	ctx := context.Background()

	// The worker gets to the smallest file first. Its replica is in place
	// and is not to be made again.
	if step, err := v.ReplicateStep(ctx, time.Now()); err != nil || !step.Done {
		t.Fatalf("ReplicateStep = %+v, %v", step, err)
	}
	had := replicaArchiveOf(t, v, files[0].ID)
	if had == "" {
		t.Fatal("the smallest file has no replica to honour")
	}

	e := precheck(t, v, "/docs")
	if !e.Possible || e.Replicas != 2 || e.ReplicaBytes != 5000 || e.Moving != 0 {
		t.Fatalf("precheck = %+v", e)
	}
	c := checkOf(t, e, EnforcePartReplication)
	if c.State != EnforceToDo || !strings.Contains(c.Detail, "2 files get a replica") ||
		!strings.Contains(c.Detail, "The 1 that already has its replica is left as it is") {
		t.Errorf("replication line = %+v", c)
	}

	var seen []RelocationProgress
	report, err := v.EnforceStoragePolicy(ctx, "/docs", func(p RelocationProgress) { seen = append(seen, p) })
	if err != nil {
		t.Fatalf("EnforceStoragePolicy: %v", err)
	}
	if report.Replicas == nil || report.Replicas.Made != 2 || report.Replicas.Failed != 0 || !report.Done() {
		t.Errorf("report = %+v, replicas %+v", report, report.Replicas)
	}
	if got := replicaArchiveOf(t, v, files[0].ID); got != had {
		t.Errorf("a replica that was already in place was made again: %s, was %s", got, had)
	}
	for _, f := range files[1:] {
		if replicaArchiveOf(t, v, f.ID) == "" {
			t.Errorf("%s has no replica after enforcing", f.Name)
		}
	}
	last := seen[len(seen)-1]
	if !last.Replicating || last.Done != 2 || last.Files != 2 || last.Bytes != 5000 || last.Total != 5000 {
		t.Errorf("the last progress report = %+v", last)
	}

	// All in place now: nothing to do, and no operation is started for it.
	e = precheck(t, v, "/docs")
	if e.Possible || e.Blocked || !strings.HasPrefix(e.Reason, "Nothing to do") {
		t.Errorf("precheck after enforcing = %+v", e)
	}
	if c := checkOf(t, e, EnforcePartReplication); c.State != EnforceInLine || !strings.Contains(c.Detail, "none is made again") {
		t.Errorf("replication line after enforcing = %+v", c)
	}
}

func TestEnforcingDoesBothHalvesAsOneRun(t *testing.T) {
	v, _ := newTestVault(t, 7)
	ids := providerIDs(t, v)
	policyDirs(t, v, "/photos")
	if err := v.SetDefaults(ids[:3], archive.Scheme{}); err != nil {
		t.Fatalf("SetDefaults: %v", err)
	}
	if err := v.SetReplication(ReplicationSettings{
		Accounts: []ReplicaAccount{{ID: ids[6], ReplicaFolder: t.TempDir()}},
	}); err != nil {
		t.Fatalf("SetReplication: %v", err)
	}
	a := mustStore(t, v, "/photos", "a.jpg", 2000)
	p := newPolicy(t, v, StoragePolicySettings{Name: "Photos", Accounts: ids[3:6], Replicate: on(true)})
	assign(t, v, "/photos", p.ID)

	report, err := v.EnforceStoragePolicy(context.Background(), "/photos", nil)
	if err != nil {
		t.Fatalf("EnforceStoragePolicy: %v", err)
	}
	if report.Relocated != 1 || report.Replicas == nil || report.Replicas.Made != 1 {
		t.Errorf("report = %+v, replicas %+v", report, report.Replicas)
	}
	if got := shardAccounts(t, v, a.ID); !sameIDs(got, ids[3:6]) {
		t.Errorf("a.jpg is on %v, want the policy's clouds", got)
	}
	if replicaArchiveOf(t, v, a.ID) == "" {
		t.Error("a.jpg has no replica after enforcing")
	}
}

func TestAStoppedEnforcementLosesNothingAndIsFinishedByAnother(t *testing.T) {
	v, files, _ := replicatedDocs(t, 1000, 2000, 3000)

	// Stopped as soon as the first replica is in hand.
	ctx, cancel := context.WithCancel(context.Background())
	report, err := v.EnforceStoragePolicy(ctx, "/docs", func(p RelocationProgress) {
		if p.Done == 1 {
			cancel()
		}
	})
	if err != nil {
		t.Fatalf("a stopped enforcement = %v, want its report", err)
	}
	if report.Replicas == nil || !report.Replicas.Stopped || report.Replicas.Made != 1 {
		t.Fatalf("replicas = %+v", report.Replicas)
	}
	first := replicaArchiveOf(t, v, files[0].ID)
	if first == "" {
		t.Fatal("the replica made before the stop was not kept")
	}

	// Asked again, only what is left is done.
	e := precheck(t, v, "/docs")
	if e.Replicas != 2 {
		t.Fatalf("after the stop %d replicas are left to make, want 2", e.Replicas)
	}
	report, err = v.EnforceStoragePolicy(context.Background(), "/docs", nil)
	if err != nil || report.Replicas.Made != 2 {
		t.Fatalf("finishing = %+v, %v", report.Replicas, err)
	}
	if got := replicaArchiveOf(t, v, files[0].ID); got != first {
		t.Error("the replica made by the stopped run was made again")
	}
}

func TestEnforcingHonoursAPauseOnReplication(t *testing.T) {
	v, _, settings := replicatedDocs(t, 1000)
	settings.Paused = true
	if err := v.SetReplication(settings); err != nil {
		t.Fatalf("SetReplication: %v", err)
	}
	e := precheck(t, v, "/docs")
	if e.Possible || !e.Blocked || !strings.Contains(e.Reason, "Replication is paused") {
		t.Errorf("precheck = %+v", e)
	}
	if _, err := v.EnforceStoragePolicy(context.Background(), "/docs", nil); !errors.Is(err, ErrCannotEnforce) {
		t.Errorf("enforcing while paused = %v, want ErrCannotEnforce", err)
	}
}
