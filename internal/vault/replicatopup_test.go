package vault

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/archive"
)

// breakFolder makes a local folder refuse writes while its account still
// answers: a plain file sits where the directory was. mendFolder puts the
// directory back, empty.
func breakFolder(t *testing.T, root string) {
	t.Helper()
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mendFolder(t *testing.T, root string) {
	t.Helper()
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
}

func step(t *testing.T, v *Vault, now time.Time) ReplicateStep {
	t.Helper()
	s, err := v.ReplicateStep(context.Background(), now)
	if err != nil {
		t.Fatalf("ReplicateStep: %v", err)
	}
	return s
}

func TestReplicaGapsPairMissingShardsWithTheAccountsThatOweThem(t *testing.T) {
	r := &Replica{TotalShards: 5, DataShards: 3, Shards: []Shard{
		{Part: 1, ProviderID: "a"}, {Part: 3, ProviderID: "c"}, {Part: 4, ProviderID: "d"},
	}}
	gaps := replicaGaps(r, []string{"a", "b", "c", "d", "e"})
	if len(gaps) != 2 || gaps[0] != (replicaGap{2, "b"}) || gaps[1] != (replicaGap{5, "e"}) {
		t.Fatalf("gaps = %+v, want shard 2 on b and shard 5 on e", gaps)
	}
	if awake := awakeGaps(gaps, map[string]string{"b": "down"}); len(awake) != 1 || awake[0].accountID != "e" {
		t.Errorf("awake gaps = %+v, want only e's", awake)
	}
	// A policy that no longer has room for every missing shard bounds it.
	if gaps := replicaGaps(r, []string{"a", "c", "d", "e"}); len(gaps) != 1 || gaps[0] != (replicaGap{2, "e"}) {
		t.Errorf("gaps with one free account = %+v, want one", gaps)
	}
	whole := &Replica{TotalShards: 2, Shards: []Shard{{Part: 1, ProviderID: "a"}, {Part: 2, ProviderID: "b"}}}
	if gaps := replicaGaps(whole, []string{"a", "b"}); len(gaps) != 0 {
		t.Errorf("gaps of a whole replica = %+v", gaps)
	}
}

func TestAReplicaIsKeptShortWhenACloudRefusesAndToppedUpWhenItIsBack(t *testing.T) {
	v, _, replicaRoots := replicaVault(t, 3, 3, archive.Scheme{Data: 2, Total: 3})
	ids := providerIDs(t, v)
	if err := v.SetReplicate("/", on(true)); err != nil {
		t.Fatal(err)
	}
	entry := uploadSized(t, v, "/", "x.bin", 3000)
	breakFolder(t, replicaRoots[2])

	// Two clouds took their shards: that is a replica, and it is kept.
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	made := step(t, v, now)
	if !made.Done || !made.Short || made.ToppedUp || made.Warning == "" {
		t.Fatalf("step with one cloud refusing = %+v; want a replica made, short, with the refusal as a warning", made)
	}
	short := v.entryByID(t, entry.ID).Replica
	if short == nil || short.Redundancy() != 2 || !short.Recoverable() {
		t.Fatalf("replica = %+v, want two of three shards recorded", short)
	}
	for _, s := range short.Shards {
		if s.ProviderID == ids[2] {
			t.Errorf("a shard is recorded on the cloud that refused it: %+v", s)
		}
	}
	v.chunks.clear()
	if got, err := readFrom(t, v, entry.ID, ReadReplica); err != nil || len(got) != 3000 {
		t.Fatalf("the short replica does not read back: %v", err)
	}
	status, _ := v.ReplicationStatus(now)
	if status.Replicated != 1 || status.Short != 1 || status.Pending != 0 || status.PendingBytes != 0 {
		t.Errorf("status = %+v, want one file replicated and short, none pending", status)
	}

	// The cloud is still refusing: the top-up fails, nothing is recorded,
	// and the file is left alone for a while rather than tried every step.
	failed := step(t, v, now)
	if failed.Done || failed.Warning == "" {
		t.Fatalf("top-up onto a cloud still refusing = %+v, want a warning", failed)
	}
	if r := v.entryByID(t, entry.ID).Replica; r != short {
		t.Errorf("the replica was changed by a top-up that failed: %+v", r)
	}
	if waited := step(t, v, now); waited.Done || waited.Idle || waited.Wait <= 0 {
		t.Errorf("the step after = %+v, want a wait: short, and left alone", waited)
	}
	if status, _ := v.ReplicationStatus(now); status.LeftAlone != 1 {
		t.Errorf("LeftAlone = %d, want the short file", status.LeftAlone)
	}

	// Back. Only the missing shard is written, to the cloud that owes it.
	mendFolder(t, replicaRoots[2])
	before := objectsUnder(t, replicaRoots[:2])
	later := now.Add(2 * replicateRetryAfter)
	topped := step(t, v, later)
	if !topped.Done || !topped.ToppedUp || topped.Short || topped.Warning != "" {
		t.Fatalf("top-up once the cloud is back = %+v; want it done, whole, without warnings", topped)
	}
	if topped.Bytes != 1000 {
		t.Errorf("the top-up was charged %d bytes, want a third of the file", topped.Bytes)
	}
	whole := v.entryByID(t, entry.ID).Replica
	if whole == short {
		t.Error("the replica was changed in place rather than replaced")
	}
	if whole.ArchiveID != short.ArchiveID || whole.Redundancy() != 3 {
		t.Fatalf("replica after the top-up = %+v, want the same archive with three shards", whole)
	}
	var back *Shard
	for i, s := range whole.Shards {
		if s.ProviderID == ids[2] {
			back = &whole.Shards[i]
		}
	}
	if back == nil || back.Size == 0 || back.Key != ChunkShardKey(whole.ArchiveID, 0, back.Part) {
		t.Fatalf("the shard recorded on the cloud that came back = %+v", back)
	}
	if got := sandObjectsIn(t, replicaRoots[2]); got != whole.ChunkCount {
		t.Errorf("the cloud that came back holds %d objects, want one per chunk (%d)", got, whole.ChunkCount)
	}
	if got := objectsUnder(t, replicaRoots[:2]); got != before {
		t.Errorf("the other replica folders hold %d objects, %d before: the top-up wrote or erased there", got, before)
	}

	// The shard that was put on is one the replica reads from.
	emptyCloud(t, replicaRoots[0])
	v.chunks.clear()
	if got, err := readFrom(t, v, entry.ID, ReadReplica); err != nil || len(got) != 3000 {
		t.Errorf("the replica does not read with the topped-up shard standing in: %v", err)
	}
	if s := step(t, v, later); !s.Idle {
		t.Errorf("the step after the top-up = %+v, want idle", s)
	}
	if status, _ := v.ReplicationStatus(later); status.Replicated != 1 || status.Short != 0 {
		t.Errorf("status = %+v, want one file replicated and none short", status)
	}
}

func TestACloudThatKeepsRefusingIsRestedAndCaughtUpWithAfterwards(t *testing.T) {
	ctx := context.Background()
	v, _, replicaRoots := replicaVault(t, 3, 3, archive.Scheme{Data: 2, Total: 3})
	ids := providerIDs(t, v)
	if err := v.SetReplicate("/", on(true)); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"a.bin", "b.bin", "c.bin"} {
		uploadSized(t, v, "/", name, 100*(i+1))
	}
	breakFolder(t, replicaRoots[2])

	// Three files, three refusals: every one is replicated on the other two
	// clouds, and the third refusal rests the cloud.
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	for i := 0; i < replicaRestStrikes; i++ {
		if s := step(t, v, now); !s.Done || !s.Short {
			t.Fatalf("step %d = %+v, want a short replica made", i, s)
		}
	}
	status, _ := v.ReplicationStatus(now)
	if status.Short != 3 || status.Pending != 0 {
		t.Fatalf("status = %+v, want three short replicas and nothing pending", status)
	}
	if len(status.Resting) != 1 || status.Resting[0].AccountID != ids[2] {
		t.Fatalf("Resting = %+v, want the refusing cloud", status.Resting)
	}
	// Dated from the step's own clock, plus however long the copy took.
	if until := status.Resting[0].Until; until.Before(now.Add(replicaRestFor)) || until.After(now.Add(replicaRestFor+time.Minute)) {
		t.Errorf("the rest runs until %v, want %v after the refusal", until, replicaRestFor)
	}

	// Nothing to do but wait for the rest: no top-up is sent at a cloud
	// being rested, and the wait is no longer than the rest.
	if s := step(t, v, now); s.Done || s.Idle || s.Warning != "" || s.Wait <= 0 || s.Wait > replicaRestFor+time.Minute {
		t.Fatalf("step with every top-up behind a rested cloud = %+v, want a wait within the rest", s)
	}

	// A new file still gets its replica, and the rested cloud is not asked.
	mendFolder(t, replicaRoots[2])
	d := uploadSized(t, v, "/", "d.bin", 400)
	s := step(t, v, now)
	if !s.Done || !s.Short || !strings.Contains(s.Warning, "left out for now") {
		t.Fatalf("step for a new file = %+v; want it replicated short, the rested cloud left out", s)
	}
	if got := sandObjectsIn(t, replicaRoots[2]); got != 0 {
		t.Errorf("%d object(s) were written to a cloud being rested", got)
	}
	if r := v.entryByID(t, d.ID).Replica; r == nil || r.Redundancy() != 2 {
		t.Fatalf("the new file's replica = %+v, want two shards", r)
	}

	// The rest runs out and the cloud takes writes again: one run catches
	// all four up, several at a time.
	later := now.Add(replicaRestFor + time.Minute)
	var mu sync.Mutex
	topped := 0
	last, err := v.ReplicateRun(ctx, ReplicateRunOptions{
		Clock: func() time.Time { return later },
		OnStep: func(s ReplicateStep) {
			mu.Lock()
			defer mu.Unlock()
			if s.Done && s.ToppedUp && !s.Short && s.Warning == "" {
				topped++
			}
		},
	})
	if err != nil || !last.Idle {
		t.Fatalf("ReplicateRun = %+v, %v; want it to end idle", last, err)
	}
	if topped != 4 {
		t.Errorf("%d replicas were topped up, want all 4", topped)
	}
	status, _ = v.ReplicationStatus(later)
	if status.Replicated != 4 || status.Short != 0 || len(status.Resting) != 0 || len(status.Active) != 0 {
		t.Errorf("status after catching up = %+v, want four whole replicas and no cloud resting", status)
	}
	if strays := replicaStrays(orphanScan(t, v).Strays); len(strays) != 0 {
		t.Errorf("the top-ups left replica shards the index does not record: %+v", strays)
	}
}

func TestSettingThePolicyAgainAsksARestedCloudAgain(t *testing.T) {
	v, _, replicaRoots := replicaVault(t, 3, 3, archive.Scheme{Data: 2, Total: 3})
	ids := providerIDs(t, v)
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	for i := 0; i < replicaRestStrikes; i++ {
		v.noteReplicaWrites(now, nil, []ShardFailure{{Part: 3, AccountID: ids[2], Reason: "refused"}})
	}
	if len(v.restingReplicaAccounts(now)) != 1 {
		t.Fatal("the cloud was not rested")
	}
	// A shard that was never sent is not a refusal.
	v.noteReplicaWrites(now, nil, []ShardFailure{{Part: 2, AccountID: ids[1], Reason: "left out", Skipped: true}})

	var chosen []ReplicaAccount
	for i, id := range ids {
		chosen = append(chosen, ReplicaAccount{ID: id, ReplicaFolder: replicaRoots[i]})
	}
	if err := v.SetReplication(ReplicationSettings{Accounts: chosen, Scheme: archive.Scheme{Data: 2, Total: 3}}); err != nil {
		t.Fatal(err)
	}
	if resting := v.restingReplicaAccounts(now); len(resting) != 0 {
		t.Errorf("resting after the policy was set again = %v, want none", resting)
	}
}

func TestTheWorkerTakesUpSeveralFilesWithinTheWindow(t *testing.T) {
	ctx := context.Background()
	v, _, _ := replicaVault(t, 3, 3, archive.Scheme{Data: 2, Total: 3})
	if err := v.SetReplicate("/", on(true)); err != nil {
		t.Fatal(err)
	}
	tune := v.Tuning()
	tune.IngestWindow, tune.UploadWindow = 2, 2 // two files, 2048 bytes between them
	v.SetTuning(tune)
	small := uploadSized(t, v, "/", "small.bin", 100)
	mid := uploadSized(t, v, "/", "mid.bin", 200)
	uploadSized(t, v, "/", "third.bin", 300)
	uploadSized(t, v, "/", "big.bin", 5000)

	now := time.Now()
	first, _, err := v.claimReplicate(now)
	if err != nil || first == nil || first.id != small.ID {
		t.Fatalf("first claim = %+v, %v; want the smallest file", first, err)
	}
	second, _, err := v.claimReplicate(now)
	if err != nil || second == nil || second.id != mid.ID {
		t.Fatalf("second claim = %+v, %v; want the next smallest, not the one in hand", second, err)
	}
	// Two slots, both taken.
	if job, wait, err := v.claimReplicate(now); err != nil || job != nil || wait.Idle || wait.Wait != replicateBusyWait {
		t.Fatalf("claim past the window = %+v, %+v, %v; want a wait", job, wait, err)
	}
	if !v.ReplicationKeepsBusy() {
		t.Error("two files in hand and the worker does not count as busy")
	}
	status, _ := v.ReplicationStatus(now)
	if len(status.Active) != 2 || status.Active[0].Path != "/small.bin" || status.Active[1].Path != "/mid.bin" || status.Current != "/small.bin" {
		t.Errorf("Active = %+v, Current = %q; want both files, the first taken up first", status.Active, status.Current)
	}

	if s, err := v.runReplicate(ctx, first, now); err != nil || !s.Done || s.Path != "/small.bin" {
		t.Fatalf("running the first = %+v, %v", s, err)
	}
	// A slot is free, and the third file fits beside the second.
	third, _, err := v.claimReplicate(now)
	if err != nil || third == nil || third.path != "/third.bin" {
		t.Fatalf("claim with a slot free = %+v, %v; want the third file", third, err)
	}
	for _, job := range []*replicateJob{second, third} {
		if s, err := v.runReplicate(ctx, job, now); err != nil || !s.Done {
			t.Fatalf("running %s = %+v, %v", job.path, s, err)
		}
	}

	// The big file weighs more than the window: it is taken up, having
	// nothing beside it, and nothing is taken up beside it.
	uploadSized(t, v, "/", "late.bin", 50)
	late, _, err := v.claimReplicate(now)
	if err != nil || late == nil || late.path != "/late.bin" {
		t.Fatalf("claim = %+v, %v; want the small late file first", late, err)
	}
	if job, wait, _ := v.claimReplicate(now); job != nil || wait.Wait != replicateBusyWait {
		t.Fatalf("the big file was taken up beside another: %+v", job)
	}
	if s, err := v.runReplicate(ctx, late, now); err != nil || !s.Done {
		t.Fatalf("running the late file = %+v, %v", s, err)
	}
	big, _, err := v.claimReplicate(now)
	if err != nil || big == nil || big.path != "/big.bin" {
		t.Fatalf("claim with nothing in hand = %+v, %v; want the big file", big, err)
	}
	if s, err := v.runReplicate(ctx, big, now); err != nil || !s.Done {
		t.Fatalf("running the big file = %+v, %v", s, err)
	}
	if s := step(t, v, now); !s.Idle {
		t.Errorf("after everything = %+v, want idle", s)
	}
	if v.ReplicationKeepsBusy() {
		t.Error("nothing in hand and the worker still counts as busy")
	}
}

func TestReplicateRunGoesOnUntilNothingIsLeftAndStopsWhenTold(t *testing.T) {
	ctx := context.Background()
	v, _, _ := replicaVault(t, 3, 3, archive.Scheme{Data: 2, Total: 3})
	if err := v.SetReplicate("/", on(true)); err != nil {
		t.Fatal(err)
	}
	names := []string{"a", "b", "c", "d", "e", "f", "g"}
	for i, name := range names {
		uploadSized(t, v, "/", name+".bin", 50+i)
	}

	// Told to stop before it starts: nothing is taken up, and the answer is
	// neither idle nor a wait.
	stopped, err := v.ReplicateRun(ctx, ReplicateRunOptions{Continue: func() bool { return false }})
	if err != nil || stopped.Idle || stopped.Wait != 0 {
		t.Fatalf("a run told to stop = %+v, %v", stopped, err)
	}
	if status, _ := v.ReplicationStatus(time.Now()); status.Replicated != 0 {
		t.Fatalf("a run told to stop made %d replica(s)", status.Replicated)
	}

	// A cancelled context is an error, and nothing is made.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := v.ReplicateRun(gone, ReplicateRunOptions{}); err == nil {
		t.Error("a run on a cancelled context returned no error")
	}

	seen := map[string]bool{}
	last, err := v.ReplicateRun(ctx, ReplicateRunOptions{OnStep: func(s ReplicateStep) {
		// Called from the goroutine that called ReplicateRun: no lock.
		if !s.Done || s.Short || s.Warning != "" {
			t.Errorf("step = %+v, want a whole replica made", s)
		}
		seen[s.Path] = true
	}})
	if err != nil || !last.Idle {
		t.Fatalf("ReplicateRun = %+v, %v; want it to end idle", last, err)
	}
	if len(seen) != len(names) {
		t.Errorf("OnStep saw %d file(s), want every one of %d once", len(seen), len(names))
	}
	if status, _ := v.ReplicationStatus(time.Now()); status.Replicated != len(names) || status.Pending != 0 {
		t.Errorf("status = %+v, want every file replicated", status)
	}

	// Locked: the run says so.
	v.Lock()
	if _, err := v.ReplicateRun(ctx, ReplicateRunOptions{}); err != ErrLocked {
		t.Errorf("a run on a locked vault = %v, want ErrLocked", err)
	}
}

func TestAShortReplicaDoesNotReplaceAFullerOneButDoesReplaceNone(t *testing.T) {
	ctx := context.Background()
	v, _, replicaRoots := replicaVault(t, 3, 3, archive.Scheme{Data: 2, Total: 3})
	if err := v.SetReplicate("/", on(true)); err != nil {
		t.Fatal(err)
	}
	held := uploadSized(t, v, "/", "held.bin", 3000)
	replicate(t, v)
	old := v.entryByID(t, held.ID).Replica

	// The replica goes stale (a password change left for later retires its
	// key) while a cloud is refusing, and a file with no replica arrives.
	breakFolder(t, replicaRoots[2])
	if _, err := v.ChangePassword(ctx, testPassword, "a new password", false); err != nil {
		t.Fatal(err)
	}
	fresh := uploadSized(t, v, "/", "fresh.bin", 100)

	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	if s := step(t, v, now); !s.Done || !s.Short || s.Path != "/fresh.bin" {
		t.Fatalf("step for the file with no replica = %+v, want a short one made", s)
	}
	if r := v.entryByID(t, fresh.ID).Replica; r == nil || r.Redundancy() != 2 {
		t.Fatalf("fresh replica = %+v", r)
	}
	// The top-up of the fresh one fails, and then it is the held file's
	// turn: its new replica would be shorter than the one it has.
	var refused ReplicateStep
	for i := 0; i < 3 && refused.Path != "/held.bin"; i++ {
		refused = step(t, v, now)
	}
	if refused.Path != "/held.bin" || refused.Done || !strings.Contains(refused.Warning, "already has") {
		t.Fatalf("step for the file with a full replica = %+v; want it refused in favour of that one", refused)
	}
	if r := v.entryByID(t, held.ID).Replica; r == nil || r.ArchiveID != old.ArchiveID || r.Redundancy() != 3 {
		t.Errorf("the full replica was replaced by a short one: %+v", r)
	}
}
