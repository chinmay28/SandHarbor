package vault

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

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
// A policy has three parts and they are enforced differently, which the
// precheck says part by part:
//
//   - clouds: what enforcing does.
//   - replication: the replication worker's to do, on its own and at the
//     vault's pace. Enforcing does not jump that queue or its budget; the
//     precheck says how much is waiting, or why nothing can be made.
//   - quota: never enforced by removing anything. A folder over its quota is
//     said to be, and stays so until somebody takes files out.
//
// A folder inside with a policy of its own is left out: it follows that
// policy, not this one, and is enforced from its own line.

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
	// EnforceOnItsOwn: out of line, and brought round without being asked.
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

	// LeftOut is the folders inside that have a policy of their own, and so
	// are not this one's to move.
	LeftOut []string `json:"left_out,omitempty"`

	// Warnings is what the move would warn about, as a move to other clouds
	// does: a file rebuilt rather than carried, a part with nowhere to go.
	Warnings []string `json:"warnings,omitempty"`

	accounts []string
	scheme   archive.Scheme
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
	replication := enforceReplicationCheck(v, m, p, dir, out.LeftOut)
	quota := enforceQuotaCheck(m, p, dir)
	v.mu.RUnlock()

	out.Checks = append(out.Checks, v.enforceCloudsCheck(out, p, missing))
	if replication != nil {
		out.Checks = append(out.Checks, *replication)
	}
	if quota != nil {
		out.Checks = append(out.Checks, *quota)
	}

	out.Possible = out.Checks[0].State == EnforceToDo
	if !out.Possible {
		out.Reason = "Nothing to do: " + lowerFirst(out.Checks[0].Detail)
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

// enforceReplicationCheck says where the folder's replicas stand. Nil when
// the policy does not speak about replication. The caller holds the read
// lock.
func enforceReplicationCheck(v *Vault, m *Manifest, p *StoragePolicy, dir string, leftOut []string) *EnforcementCheck {
	if p.Replicate == nil && len(p.ReplicaAccounts) == 0 {
		return nil
	}
	check := func(state, format string, args ...any) *EnforcementCheck {
		return &EnforcementCheck{Part: EnforcePartReplication, State: state, Detail: fmt.Sprintf(format, args...)}
	}

	skip := relocationOptions{except: leftOut}
	targets := v.replicaTargetsLocked()
	var wanted, pending int
	var pendingBytes int64
	for _, e := range m.Entries {
		if !underDir(e.Dir, dir) || skip.leftOut(e.Dir) || !replicatedLocked(m, e) {
			continue
		}
		wanted++
		if !v.replicaFitsLocked(e, targets.of(e)) {
			pending++
			pendingBytes += e.Size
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
	switch {
	case base == nil || len(base.Accounts) == 0:
		return check(EnforceBlocked,
			"Replication is not set up for this vault, so no replica can be made for the %d %s. "+
				"Set it up in Vault settings › Replication.",
			wanted, pluralWord(wanted, "file that wants one", "files that want one"))
	case base.Paused && pending > 0:
		return check(EnforceBlocked,
			"Replication is paused, so the %d %s (%s) waiting for a replica will not get one. "+
				"Resume it in Vault settings › Replication.",
			pending, pluralWord(pending, "file", "files"), humanBytes(pendingBytes))
	case pending == 0:
		return check(EnforceInLine, "%s a replica on the right clouds.",
			pluralWord(wanted, "The one replicated file has", fmt.Sprintf("All %d replicated files have", wanted)))
	}
	return check(EnforceOnItsOwn,
		"%d %s (%s) waiting for a replica. The replication worker makes them on its own, at the vault's "+
			"pace — enforcing does not jump that queue.",
		pending, pluralWord(pending, "file is", "files are"), humanBytes(pendingBytes))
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

// EnforceStoragePolicy brings the files under dir onto the default clouds of
// the policy assigned to it. The precheck is run first, and a policy it says
// cannot be enforced is refused with an *EnforcementError carrying it — and
// nothing is touched.
//
// What follows is a relocation and has a relocation's guarantees: each file
// commits on its own, so it is safe to interrupt and safe to run again. watch
// may be nil.
func (v *Vault) EnforceStoragePolicy(ctx context.Context, dir string, watch func(RelocationProgress)) (*RelocationReport, error) {
	check, err := v.PlanStoragePolicyEnforcement(dir)
	if err != nil {
		return nil, err
	}
	if !check.Possible {
		return nil, &EnforcementError{Check: check}
	}
	return v.relocate(ctx, MainScope, check.Dir, check.accounts, check.scheme,
		relocationOptions{except: check.LeftOut}, nil, watch)
}

// lowerFirst puts a sentence after a colon. A sentence that opens with a
// name — a quoted policy, a path — is left as it is.
func lowerFirst(s string) string {
	if s == "" || s[0] < 'A' || s[0] > 'Z' {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}
