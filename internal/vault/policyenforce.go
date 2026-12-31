package vault

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/chinmay28/SandHarbor/internal/archive"
)

// Enforcing a storage policy on a folder.
//
// A policy's default clouds are for files stored from then on (storagepolicy.
// go), so a policy given to a folder that already has files in it leaves them
// where they were. Enforcing is the act that brings them round: every file
// under the folder is moved onto the policy's default clouds, under the
// policy's code, by the same machinery a hand-driven move between clouds uses
// (relocate.go) — only the parts that are in the wrong place travel, each file
// commits on its own, and running it again finishes whatever was left.
//
// It comes in two halves, and the first is the one that matters: a precheck
// that says, before a byte moves and without contacting an account, what
// enforcing would do and — where it cannot — why not. The run asks the same
// question again and refuses with the same sentence, so a caller that skipped
// the precheck is told exactly what one that asked was.
//
// What is already in place is left alone, and that is most of the point. A
// part already on one of the policy's clouds is not copied. A file whose
// replica is the one the policy asks for is not replicated again, and one
// whose replica is only short of a shard has that shard put on rather than
// the whole replica remade. A folder where all of it holds has nothing to
// enforce, and is told so instead of being walked.
//
// A policy has three parts and they are enforced differently, which the
// precheck says part by part:
//
//   - clouds: files are moved onto the policy's default clouds.
//   - replication: files that should have a replica and do not are given one
//     now, on the clouds the policy sends replicas to. This is the replication
//     worker's own work done ahead of its queue, for this folder: charged to
//     the vault's meter, but not made to wait on it. A pause is honoured — it
//     is a setting somebody made — and so is a cloud being rested.
//   - quota: never enforced by removing anything. A folder over its quota is
//     said to be, and stays so until somebody takes files out.
//
// A folder inside with a policy of its own is left out: it follows that
// policy, not this one, and is enforced from its own line.
//
// The run is one background job from start to finish. It stops when its
// context ends, between files or partway through one, and loses nothing by
// it: every file moved or replicated is already committed.

// The parts of a policy a precheck speaks about.
const (
	EnforcePartClouds      = "clouds"
	EnforcePartReplication = "replication"
	EnforcePartQuota       = "quota"
)

// What a precheck finds a part to be.
const (
	// EnforceInLine: nothing to do — what is stored already follows the policy,
	// or the policy does not speak about this part.
	EnforceInLine = "ok"
	// EnforceToDo: out of line, and enforcing brings it round.
	EnforceToDo = "todo"
	// EnforceOnItsOwn: out of line, and being brought round already, by the
	// replication worker.
	EnforceOnItsOwn = "auto"
	// EnforceBlocked: out of line, and it cannot be brought round as things
	// stand. Detail says why.
	EnforceBlocked = "blocked"
)

// EnforcementCheck is what the precheck found for one part of the policy.
type EnforcementCheck struct {
	Part   string `json:"part"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

// PolicyEnforcement is the precheck: what enforcing a folder's policy would
// do, worked out from the index alone.
type PolicyEnforcement struct {
	Dir      string `json:"dir"`
	PolicyID string `json:"policy_id"`
	Policy   string `json:"policy"`

	// Possible says whether there is anything for enforcing to do that it can
	// do. When it is false Reason says why in a sentence: something stands in
	// the way (Blocked), or there is simply nothing out of line.
	Possible bool   `json:"possible"`
	Blocked  bool   `json:"blocked"`
	Reason   string `json:"reason,omitempty"`

	// Checks is one line for each part of the policy, clouds first.
	Checks []EnforcementCheck `json:"checks"`

	// What the move comes to, when there is one: the files in scope, how many
	// of them are touched and how many of those are rebuilt rather than
	// carried, and the bytes that travel.
	Files   int   `json:"files"`
	Moving  int   `json:"moving"`
	Rebuilt int   `json:"rebuilt"`
	Bytes   int64 `json:"bytes"`

	// Replicas is how many files get a replica made or topped up, and
	// ReplicaBytes what that reads and writes. Files whose replica is already
	// in place are not counted: nothing is done to them.
	Replicas     int   `json:"replicas"`
	ReplicaBytes int64 `json:"replica_bytes"`

	// LeftOut is the folders inside that have a policy of their own, and so
	// are not this one's to move.
	LeftOut []string `json:"left_out,omitempty"`

	// Warnings is what the move would warn about, as a move to other clouds
	// does: a file rebuilt rather than carried, a part with nowhere to go.
	Warnings []string `json:"warnings,omitempty"`

	accounts []string
	scheme   archive.Scheme
	// move says the clouds part has work, and replicaIDs is the files the
	// replication part has work for, smallest first.
	move       bool
	replicaIDs []string
}

// ReplicaTally is what an enforcement did about replicas.
type ReplicaTally struct {
	// Made is replicas made whole and ToppedUp replicas that only had missing
	// shards put on. Short counts the ones among both that landed readable
	// but still a shard down, because a cloud would not take its share.
	Made     int `json:"made"`
	ToppedUp int `json:"topped_up"`
	Short    int `json:"short,omitempty"`

	// InPlace is files that turned out to need nothing by the time they were
	// reached — the worker got there first — and Failed the ones that were
	// tried and could not be done. Stopped says the run ended before the
	// list did.
	InPlace int  `json:"in_place,omitempty"`
	Failed  int  `json:"failed,omitempty"`
	Stopped bool `json:"stopped,omitempty"`
}

// ErrCannotEnforce is what every refusal to enforce a policy wraps.
var ErrCannotEnforce = errors.New("the storage policy cannot be enforced")

// EnforcementError is a run refused by its precheck. Its text is the
// precheck's reason.
type EnforcementError struct {
	Check *PolicyEnforcement
}

func (e *EnforcementError) Error() string { return e.Check.Reason }

func (e *EnforcementError) Is(target error) bool { return target == ErrCannotEnforce }

// enforcementWarningLimit keeps a precheck over a large folder to a page: the
// move's warnings are one a file.
const enforcementWarningLimit = 20

// PlanStoragePolicyEnforcement is the precheck for enforcing the policy
// assigned to dir. It contacts no account. The error is for a question that
// cannot be asked — a locked vault, a folder with no policy of its own; a
// policy that cannot be enforced is an answer, with Possible false.
func (v *Vault) PlanStoragePolicyEnforcement(dir string) (*PolicyEnforcement, error) {
	dir = CleanDir(dir)

	v.mu.RLock()
	if v.dataKey == nil {
		v.mu.RUnlock()
		return nil, ErrLocked
	}
	m := v.manifest
	if !m.FolderExists(dir) {
		v.mu.RUnlock()
		return nil, fmt.Errorf("no such folder: %s", dir)
	}
	p := m.assignedPolicy(dir)
	if p == nil {
		v.mu.RUnlock()
		return nil, fmt.Errorf("%w: %s has no storage policy of its own to enforce", ErrNoStoragePolicy, dir)
	}
	p = p.clone()

	out := &PolicyEnforcement{Dir: dir, PolicyID: p.ID, Policy: p.Name}
	for inner := range m.FolderPolicies {
		if inner != dir && underDir(inner, dir) && m.assignedPolicy(inner) != nil {
			out.LeftOut = append(out.LeftOut, inner)
		}
	}
	sort.Strings(out.LeftOut)

	missing := 0
	for _, id := range p.Accounts {
		if _, ok := v.configForLocked(id); !ok {
			missing++
		}
	}
	replication := v.enforceReplicationCheck(out, m, p, time.Now())
	quota := enforceQuotaCheck(m, p, dir)
	v.mu.RUnlock()

	clouds := v.enforceCloudsCheck(out, p, missing)
	out.move = clouds.State == EnforceToDo
	out.Checks = append(out.Checks, clouds)
	if replication != nil {
		out.Checks = append(out.Checks, *replication)
	}
	if quota != nil {
		out.Checks = append(out.Checks, *quota)
	}

	out.Possible = out.move || len(out.replicaIDs) > 0
	if !out.Possible {
		out.Reason = fmt.Sprintf("Nothing to do: everything in %s already follows “%s”.", dir, p.Name)
		for _, c := range out.Checks {
			if c.State == EnforceOnItsOwn {
				out.Reason = "Nothing to do here: " + lowerFirst(c.Detail)
			}
		}
		for _, c := range out.Checks {
			if c.State == EnforceBlocked {
				out.Blocked, out.Reason = true, c.Detail
				break
			}
		}
	}
	return out, nil
}

// enforceCloudsCheck judges the part enforcing acts on, and fills in what the
// move comes to. It takes the lock itself, through the planner.
func (v *Vault) enforceCloudsCheck(out *PolicyEnforcement, p *StoragePolicy, missing int) EnforcementCheck {
	check := func(state, format string, args ...any) EnforcementCheck {
		return EnforcementCheck{Part: EnforcePartClouds, State: state, Detail: fmt.Sprintf(format, args...)}
	}

	if len(p.Accounts) == 0 {
		return check(EnforceInLine,
			"“%s” names no default clouds, so files stay on the clouds they are on.", p.Name)
	}
	if missing > 0 {
		return check(EnforceBlocked,
			"%d of the %d default clouds “%s” names %s not connected on this machine, so files cannot be "+
				"brought onto them. Connect %s here, or take %s out of the policy.",
			missing, len(p.Accounts), p.Name, pluralWord(missing, "is", "are"),
			pluralWord(missing, "it", "them"), pluralWord(missing, "it", "them"))
	}

	var scheme archive.Scheme
	if p.Scheme != "" {
		parsed, err := archive.ParseScheme(p.Scheme)
		if err != nil {
			return check(EnforceBlocked, "“%s” names a code this version cannot read (%s).", p.Name, p.Scheme)
		}
		scheme = parsed
	}

	plan, err := v.planRelocation(MainScope, out.Dir, p.Accounts, scheme, relocationOptions{except: out.LeftOut})
	if err != nil {
		return check(EnforceBlocked, "Files cannot be moved onto the policy's clouds: %v.", err)
	}
	out.accounts, out.scheme = p.Accounts, scheme
	out.Files = plan.Total
	out.Rebuilt = plan.Recoded
	out.Bytes = plan.Bytes + plan.RecodeBytes

	stranded := 0
	for i := range plan.Files {
		fp := &plan.Files[i]
		if fp.Changed() {
			out.Moving++
		} else if len(fp.Stranded) > 0 {
			stranded++
		}
	}
	out.Warnings = plan.Warnings
	if len(out.Warnings) > enforcementWarningLimit {
		more := len(out.Warnings) - enforcementWarningLimit
		out.Warnings = append(out.Warnings[:enforcementWarningLimit:enforcementWarningLimit],
			fmt.Sprintf("…and %d more of the same kind", more))
	}

	on := fmt.Sprintf("%d clouds", len(plan.Accounts))
	if p.Scheme != "" {
		on += ", " + p.Scheme
	}
	switch {
	case plan.Total == 0:
		return check(EnforceInLine, "There are no files in %s yet.", out.Dir)
	case out.Moving == 0 && stranded > 0:
		return check(EnforceBlocked,
			"%d %s parts on a cloud that is no longer connected, so there is nothing to copy them from. "+
				"Reconnect that cloud, or rebuild the files from a replica.",
			stranded, pluralWord(stranded, "file has", "files have"))
	case out.Moving == 0:
		return check(EnforceInLine, "%s already on the policy's clouds (%s).",
			pluralWord(plan.Total, "The one file is", fmt.Sprintf("All %d files are", plan.Total)), on)
	}

	detail := fmt.Sprintf("%d of %d %s onto the policy's clouds (%s) — %s to copy",
		out.Moving, plan.Total, pluralWord(out.Moving, "file moves", "files move"), on, humanBytes(out.Bytes))
	if out.Rebuilt > 0 {
		detail += fmt.Sprintf(", %d of them rebuilt under a different code rather than carried", out.Rebuilt)
	}
	return check(EnforceToDo, "%s.", detail)
}

// enforceReplicationCheck says where the folder's replicas stand, and fills
// in the files enforcing would make one for. Nil when the policy does not
// speak about replication. The caller holds the read lock.
//
// A file is sorted into exactly one of: in place (a replica on the right
// clouds, every shard there — nothing is done), in the worker's hands
// already, work (a replica to make, or a short one to top up), and stuck
// (work that a rested cloud stands in the way of).
func (v *Vault) enforceReplicationCheck(out *PolicyEnforcement, m *Manifest, p *StoragePolicy, now time.Time) *EnforcementCheck {
	if p.Replicate == nil && len(p.ReplicaAccounts) == 0 {
		return nil
	}
	check := func(state, format string, args ...any) *EnforcementCheck {
		return &EnforcementCheck{Part: EnforcePartReplication, State: state, Detail: fmt.Sprintf(format, args...)}
	}

	v.replicateMu.Lock()
	resting := v.replicate.rests.resting(now)
	inHand := make(map[string]bool, len(v.replicate.active))
	for id := range v.replicate.active {
		inHand[id] = true
	}
	v.replicateMu.Unlock()

	skip := relocationOptions{except: out.LeftOut}
	targets := v.replicaTargetsLocked()
	type job struct {
		id   string
		size int64
	}
	var work []job
	var wanted, inPlace, busy, topUps, stuck int
	var workBytes int64
	rested := map[string]bool{}
	for _, e := range m.Entries {
		if !underDir(e.Dir, out.Dir) || skip.leftOut(e.Dir) || !replicatedLocked(m, e) {
			continue
		}
		wanted++
		target := targets.of(e)
		switch {
		case target == nil:
			// No replication set up: counted, and said below.
		case v.replicaCurrentLocked(e, target):
			inPlace++
		case inHand[e.ID]:
			busy++
		default:
			topUp, cost, ok := v.replicaWorkLocked(e, target, resting, replicaReach(target, resting))
			if !ok {
				stuck++
				for _, id := range target.Accounts {
					if _, is := resting[id]; is {
						rested[id] = true
					}
				}
				continue
			}
			if topUp {
				topUps++
			}
			work = append(work, job{e.ID, e.Size})
			workBytes += cost
		}
	}

	if p.Replicate != nil && !*p.Replicate {
		if wanted == 0 {
			return check(EnforceInLine, "Files here are kept out of replication.")
		}
		return check(EnforceInLine,
			"%d %s still replicated: a file's or folder's own Replicate choice beats the policy.",
			wanted, pluralWord(wanted, "file is", "files are"))
	}
	if wanted == 0 {
		return check(EnforceInLine, "No file here is waiting for a replica.")
	}
	base := m.Replication
	if base == nil || len(base.Accounts) == 0 {
		return check(EnforceBlocked,
			"Replication is not set up for this vault, so no replica can be made for the %d %s. "+
				"Set it up in Vault settings › Replication.",
			wanted, pluralWord(wanted, "file that wants one", "files that want one"))
	}
	kept := ""
	if inPlace > 0 {
		kept = fmt.Sprintf(" The %d that already %s left as %s.", inPlace,
			pluralWord(inPlace, "has its replica is", "have theirs are"), pluralWord(inPlace, "it is", "they are"))
	}
	pending := wanted - inPlace
	switch {
	case pending == 0:
		return check(EnforceInLine, "%s a replica on the right clouds already, so none is made again.",
			pluralWord(wanted, "The one replicated file has", fmt.Sprintf("All %d replicated files have", wanted)))
	case base.Paused:
		return check(EnforceBlocked,
			"Replication is paused, so the %d %s waiting for a replica will not get one. "+
				"Resume it in Vault settings › Replication.%s",
			pending, pluralWord(pending, "file", "files"), kept)
	case len(work) == 0 && stuck > 0:
		names := make([]string, 0, len(rested))
		for id := range rested {
			if cfg, ok := v.configForLocked(id); ok {
				names = append(names, cfg.Name)
			}
		}
		sort.Strings(names)
		return check(EnforceBlocked,
			"%d %s waiting for a replica, but %s %s being rested after refusing writes. "+
				"Try again once %s.%s",
			stuck, pluralWord(stuck, "file is", "files are"), strings.Join(names, ", "),
			pluralWord(len(names), "is", "are"),
			pluralWord(len(names), "it answers", "they answer"), kept)
	case len(work) == 0:
		return check(EnforceOnItsOwn, "The replication worker is making the replica of the %d %s still waiting.%s",
			busy, pluralWord(busy, "file", "files"), kept)
	}

	// Smallest first, as the worker takes them: the most files safe soonest.
	sort.Slice(work, func(i, j int) bool {
		if work[i].size != work[j].size {
			return work[i].size < work[j].size
		}
		return work[i].id < work[j].id
	})
	for _, w := range work {
		out.replicaIDs = append(out.replicaIDs, w.id)
	}
	out.Replicas, out.ReplicaBytes = len(work), workBytes

	detail := fmt.Sprintf("%d %s a replica — %s to copy", len(work), pluralWord(len(work), "file gets", "files get"), humanBytes(workBytes))
	if topUps > 0 {
		detail += fmt.Sprintf(", %d of them only the shards their replica is missing", topUps)
	}
	detail += "."
	if stuck > 0 {
		detail += fmt.Sprintf(" %d more %s on a cloud that is being rested.", stuck, pluralWord(stuck, "waits", "wait"))
	}
	return check(EnforceToDo, "%s%s", detail, kept)
}

// enforceQuotaCheck says where the folder stands against the policy's quota.
// Nil when the policy has none. The caller holds the read lock.
func enforceQuotaCheck(m *Manifest, p *StoragePolicy, dir string) *EnforcementCheck {
	if p.QuotaBytes <= 0 {
		return nil
	}
	used := m.bytesUnder(dir)
	if used > p.QuotaBytes {
		return &EnforcementCheck{Part: EnforcePartQuota, State: EnforceBlocked, Detail: fmt.Sprintf(
			"%s holds %s, which is %s over its %s quota. A quota removes nothing, so this cannot be enforced: "+
				"nothing more goes in until files are deleted or moved out.",
			dir, humanBytes(used), humanBytes(used-p.QuotaBytes), humanBytes(p.QuotaBytes))}
	}
	return &EnforcementCheck{Part: EnforcePartQuota, State: EnforceInLine, Detail: fmt.Sprintf(
		"%s of the %s quota is used.", humanBytes(used), humanBytes(p.QuotaBytes))}
}

// EnforceStoragePolicy brings what is under dir into line with the policy
// assigned to it: files onto its default clouds, then a replica for each file
// that should have one and does not. The precheck is run first, and a policy
// it says cannot be enforced is refused with an *EnforcementError carrying it
// — and nothing is touched.
//
// It is meant to be run in the background and stopped by ending ctx. Each
// file commits on its own, in both halves, so stopping loses nothing and
// running it again does only what is left. The report is returned even when
// it was stopped. watch may be nil; it is told about both halves as one run.
func (v *Vault) EnforceStoragePolicy(ctx context.Context, dir string, watch func(RelocationProgress)) (*RelocationReport, error) {
	check, err := v.PlanStoragePolicyEnforcement(dir)
	if err != nil {
		return nil, err
	}
	if !check.Possible {
		return nil, &EnforcementError{Check: check}
	}

	// One bar over both halves: the move's files and bytes, then the
	// replicas'.
	var movedFiles int
	var movedBytes int64
	if check.move {
		movedFiles, movedBytes = check.Files, check.Bytes
	}
	files, total := movedFiles+check.Replicas, movedBytes+check.ReplicaBytes
	say := func(p RelocationProgress) {
		if watch != nil {
			p.Files, p.Total = files, total
			watch(p)
		}
	}

	report := &RelocationReport{Path: check.Dir, Folder: true}
	if check.move {
		report, err = v.relocate(ctx, MainScope, check.Dir, check.accounts, check.scheme,
			relocationOptions{except: check.LeftOut}, nil, say)
		if err != nil {
			return report, err
		}
	}
	if len(check.replicaIDs) == 0 {
		return report, nil
	}

	tally := &ReplicaTally{}
	report.Replicas = tally
	var done int64
	for i, id := range check.replicaIDs {
		if ctx.Err() != nil {
			tally.Stopped = true
			report.Warnings = append(report.Warnings, fmt.Sprintf(
				"stopped after %d of %d replica(s): %v", i, len(check.replicaIDs), ctx.Err()))
			break
		}
		now := time.Now()
		job, err := v.claimReplicaOf(now, id)
		if err != nil {
			// Locked, or replication paused or taken away since the precheck:
			// true of every file after this one too.
			tally.Stopped = true
			report.Warnings = append(report.Warnings, err.Error())
			if errors.Is(err, ErrLocked) {
				return report, err
			}
			break
		}
		if job == nil {
			tally.InPlace++
			continue
		}
		at := RelocationProgress{Path: job.path, File: movedFiles + i + 1, Done: movedFiles + i, Bytes: movedBytes + done, Replicating: true}
		say(at)
		step, err := v.runReplicate(ctx, job, now)
		switch {
		case err != nil && ctx.Err() != nil:
			// Stopped partway through this file: its replica is as it was.
			continue
		case err != nil:
			return report, err
		case step.Done && step.ToppedUp:
			tally.ToppedUp++
		case step.Done:
			tally.Made++
		case step.Warning != "":
			tally.Failed++
		default:
			// Nothing was wrong and nothing was needed: deleted, or brought
			// round, between the claim and the work.
			tally.InPlace++
		}
		if step.Done && step.Short {
			tally.Short++
		}
		if step.Warning != "" {
			report.Warnings = append(report.Warnings, step.Warning)
		}
		done += job.cost
		at.Done, at.Bytes = at.Done+1, movedBytes+done
		say(at)
	}
	return report, nil
}

// claimReplicaOf takes up one named file's replica for an enforcement, the
// way claimReplicate takes up the worker's next: judged again under the lock,
// charged to the meter, and entered among the files in hand so the worker
// leaves it alone. Two things differ, both because a person asked for this
// file now: the meter is charged but not waited on, and a file being left
// alone after an earlier failure is tried again.
//
// A nil job is a file with nothing to be done: gone, no longer replicated,
// holding a current replica, in the worker's hands, or behind a rested cloud.
// The error is the vault locked, or replication no longer running.
func (v *Vault) claimReplicaOf(now time.Time, id string) (*replicateJob, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return nil, ErrLocked
	}
	policy := v.manifest.Replication
	if !policy.Active() {
		return nil, fmt.Errorf("replication was paused or taken away, so no more replicas were made")
	}
	v.replicateMu.Lock()
	defer v.replicateMu.Unlock()
	mem := &v.replicate

	e := v.manifest.ByID(id)
	if e == nil || !replicatedLocked(v.manifest, e) || mem.active[id] != nil {
		return nil, nil
	}
	target := v.replicaTargetsLocked().of(e)
	if v.replicaCurrentLocked(e, target) {
		return nil, nil
	}
	resting := mem.rests.resting(now)
	topUp, cost, ok := v.replicaWorkLocked(e, target, resting, replicaReach(target, resting))
	if !ok {
		return nil, nil
	}

	meter := policy.pacer()
	meter.Spend(now, cost)
	policy.adopt(meter)

	mem.seq++
	job := &replicateJob{id: e.ID, path: e.Path(), seq: mem.seq, size: e.Size, cost: cost, topUp: topUp}
	if mem.active == nil {
		mem.active = map[string]*replicateJob{}
	}
	mem.active[job.id] = job
	return job, nil
}

// lowerFirst puts a sentence after a colon. A sentence that opens with a
// name — a quoted policy, a path — is left as it is.
func lowerFirst(s string) string {
	if s == "" || s[0] < 'A' || s[0] > 'Z' {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}
