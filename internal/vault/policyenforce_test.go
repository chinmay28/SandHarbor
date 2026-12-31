package vault

import (
	"context"
	"errors"
	"strings"
	"testing"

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

func TestThePrecheckLeavesReplicasToTheWorker(t *testing.T) {
	v, _ := newTestVault(t, 4)
	ids := providerIDs(t, v)
	policyDirs(t, v, "/docs")
	mustStore(t, v, "/docs", "one", 4000)
	if err := v.SetReplication(ReplicationSettings{
		Accounts: []ReplicaAccount{{ID: ids[3], ReplicaFolder: t.TempDir()}},
	}); err != nil {
		t.Fatalf("SetReplication: %v", err)
	}
	p := newPolicy(t, v, StoragePolicySettings{Name: "Copies", Replicate: on(true)})
	assign(t, v, "/docs", p.ID)

	e := precheck(t, v, "/docs")
	if c := checkOf(t, e, EnforcePartReplication); c.State != EnforceOnItsOwn || !strings.Contains(c.Detail, "1 file is") {
		t.Errorf("replication line = %+v", c)
	}
	// Nothing for enforcing to do, and nothing in its way either.
	if e.Possible || e.Blocked {
		t.Errorf("precheck = %+v", e)
	}
}
