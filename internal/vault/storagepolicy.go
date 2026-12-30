package vault

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/chinmay28/SandHarbor/internal/archive"
	"github.com/google/uuid"
)

// A storage policy is a named set of answers about where a folder's files are
// kept, made once in settings and given to as many folders as want it:
//
//   - the default clouds, and the code, an upload into the folder uses when
//     it names none of its own — in place of the vault's default;
//   - whether the folder is replicated;
//   - the clouds its replicas go to, in place of the vault's replication
//     clouds;
//   - a quota: how many bytes of files the folder may hold.
//
// A folder follows the nearest policy assigned at or above it, and whatever
// that policy leaves unset follows the vault's own settings — a policy with
// no default clouds does not reach past itself to a policy further up.
//
// Quotas are the one part that is not "nearest wins". A quota is a limit on a
// directory, and a file under /a/b is under /a as well: every quota at or
// above a folder holds for it, so the tightest one is what binds. For the
// same reason a quota may not be larger than one that encloses it — such a
// quota could never be reached, and would only ever mislead — which is
// checked whenever a policy is assigned or its quota changed.
//
// Everything here is honoured by the vault, not by a caller: an upload from
// the browser, the CLI, a WebDAV client or an import all come through the
// same scatter and the same commit, and that is where a policy is read.
//
// Main vault only, like replication: a sub vault keeps default clouds of its
// own (subdefaults.go) and nothing in it replicates.

// StoragePolicy is one named policy as the index keeps it.
type StoragePolicy struct {
	ID   string `json:"id"`
	Name string `json:"name"`

	// Accounts and Scheme are the default clouds for uploads into a folder
	// with this policy, as Defaults carries them. No accounts means the
	// vault's own default applies.
	Accounts []string `json:"accounts,omitempty"`
	Scheme   string   `json:"scheme,omitempty"`

	// Replicate says whether a folder with this policy is replicated. Nil
	// leaves the question to the folder's own setting and its parents'.
	Replicate *bool `json:"replicate,omitempty"`

	// ReplicaAccounts, with ReplicaDataShards and ReplicaTotalShards, are the
	// clouds and the code replicas of files under this policy go to, in place
	// of the replication policy's. Empty means the vault's.
	ReplicaAccounts    []string `json:"replica_accounts,omitempty"`
	ReplicaDataShards  int      `json:"replica_data_shards,omitempty"`
	ReplicaTotalShards int      `json:"replica_total_shards,omitempty"`

	// QuotaBytes is how many bytes of files — their own size, before
	// compression and coding — a folder with this policy may hold, counting
	// everything beneath it. Zero is no quota.
	QuotaBytes int64 `json:"quota_bytes,omitempty"`

	// UpdatedAt is when the policy was last set, which is what decides
	// between two machines' versions of it in a merge.
	UpdatedAt time.Time `json:"updated_at"`
}

func (p *StoragePolicy) clone() *StoragePolicy {
	if p == nil {
		return nil
	}
	c := *p
	c.Accounts = append([]string(nil), p.Accounts...)
	c.ReplicaAccounts = append([]string(nil), p.ReplicaAccounts...)
	if p.Replicate != nil {
		on := *p.Replicate
		c.Replicate = &on
	}
	return &c
}

// replicaScheme is the code the policy's own replication clouds are cut with.
func (p *StoragePolicy) replicaScheme() archive.Scheme {
	return archive.Scheme{Data: p.ReplicaDataShards, Total: p.ReplicaTotalShards}
}

// StoragePolicySettings is a policy as a caller sets it.
type StoragePolicySettings struct {
	Name string

	// Accounts and Scheme are judged exactly as the vault's default clouds
	// are (SetDefaults).
	Accounts []string
	Scheme   archive.Scheme

	Replicate *bool

	// ReplicaAccounts are judged as the replication policy's are
	// (SetReplication), with one allowance: an account that already has a
	// replica folder may be named without one, and keeps the one it has.
	ReplicaAccounts []ReplicaAccount
	ReplicaScheme   archive.Scheme

	QuotaBytes int64
}

// ErrNoStoragePolicy is returned when a storage policy is named that the
// vault does not have.
var ErrNoStoragePolicy = errors.New("no such storage policy")

// ErrQuotaExceeded is what every refusal on account of a folder's quota
// wraps.
var ErrQuotaExceeded = errors.New("storage quota exceeded")

// QuotaError is a write refused because it would take a folder past the
// quota its storage policy sets.
type QuotaError struct {
	Dir    string // the folder whose quota it is
	Policy string // the policy's name
	Limit  int64
	Used   int64
	Adding int64
}

func (e *QuotaError) Error() string {
	return fmt.Sprintf(
		"%s is limited to %s by its storage policy %q and holds %s; %s more does not fit",
		e.Dir, humanBytes(e.Limit), e.Policy, humanBytes(e.Used), humanBytes(e.Adding))
}

func (e *QuotaError) Is(target error) bool { return target == ErrQuotaExceeded }

// humanBytes writes a size the way a person reads one.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// ---------------------------------------------------------------------------
// What the index answers
// ---------------------------------------------------------------------------

// parentOf is the folder a folder is in. The root is its own parent.
func parentOf(dir string) string {
	if dir == "/" {
		return "/"
	}
	return CleanDir(path.Dir(dir))
}

// assignedPolicy is the policy assigned to exactly this folder, or nil. An
// assignment naming a policy that is gone — one machine deleted it while
// another assigned it — is no assignment.
func (m *Manifest) assignedPolicy(dir string) *StoragePolicy {
	id, ok := m.FolderPolicies[dir]
	if !ok {
		return nil
	}
	return m.StoragePolicies[id]
}

// storagePolicyAt is the policy a folder follows: the nearest one assigned at
// or above it, and the folder it was assigned to. Nil when there is none.
func (m *Manifest) storagePolicyAt(dir string) (*StoragePolicy, string) {
	if len(m.FolderPolicies) == 0 {
		return nil, ""
	}
	for at := CleanDir(dir); ; at = parentOf(at) {
		if p := m.assignedPolicy(at); p != nil {
			return p, at
		}
		if at == "/" {
			return nil, ""
		}
	}
}

// folderQuota is one quota standing over a folder.
type folderQuota struct {
	dir    string
	policy *StoragePolicy
}

// quotasOver is every quota a file in dir counts against: the one on dir
// itself and the ones on each folder above it, nearest first.
func (m *Manifest) quotasOver(dir string) []folderQuota {
	if len(m.FolderPolicies) == 0 {
		return nil
	}
	var out []folderQuota
	for at := CleanDir(dir); ; at = parentOf(at) {
		if p := m.assignedPolicy(at); p != nil && p.QuotaBytes > 0 {
			out = append(out, folderQuota{dir: at, policy: p})
		}
		if at == "/" {
			return out
		}
	}
}

// bytesUnder is what the files at and below a folder come to.
func (m *Manifest) bytesUnder(dir string) int64 {
	var total int64
	for _, e := range m.Entries {
		if underDir(e.Dir, dir) {
			total += e.Size
		}
	}
	return total
}

// quotaLedger answers "would this fit" for a run of changes made under one
// lock, counting each quota'd folder once and keeping the count true as the
// changes are admitted — so a batch of ten thousand moves is not ten
// thousand walks of the index.
type quotaLedger struct {
	m    *Manifest
	used map[string]int64
}

// quotaLedger is nil when no folder has a quota, which is almost every vault,
// and a nil ledger admits everything.
func (m *Manifest) quotaLedger() *quotaLedger {
	for dir := range m.FolderPolicies {
		if p := m.assignedPolicy(dir); p != nil && p.QuotaBytes > 0 {
			return &quotaLedger{m: m, used: map[string]int64{}}
		}
	}
	return nil
}

func (q *quotaLedger) usedIn(dir string) int64 {
	used, ok := q.used[dir]
	if !ok {
		used = q.m.bytesUnder(dir)
		q.used[dir] = used
	}
	return used
}

// admit asks whether size bytes may arrive in the folder to, and counts them
// if so. from is where they are now, for a move, or empty for bytes that are
// new to the vault: a quota that already stands over from already counts
// them, so a move within a quota'd folder is never refused by it. Bytes that
// are not arriving — a file replaced by a smaller one — always fit.
func (q *quotaLedger) admit(from, to string, size int64) error {
	if q == nil || size <= 0 {
		return nil
	}
	over := q.m.quotasOver(to)
	arriving := over[:0:0]
	for _, quota := range over {
		if from != "" && underDir(from, quota.dir) {
			continue
		}
		if used := q.usedIn(quota.dir); used+size > quota.policy.QuotaBytes {
			return &QuotaError{
				Dir: quota.dir, Policy: quota.policy.Name,
				Limit: quota.policy.QuotaBytes, Used: used, Adding: size,
			}
		}
		arriving = append(arriving, quota)
	}
	for _, quota := range arriving {
		q.used[quota.dir] += size
	}
	if from != "" {
		for _, quota := range q.m.quotasOver(from) {
			if !underDir(to, quota.dir) {
				if _, counted := q.used[quota.dir]; counted {
					q.used[quota.dir] -= size
				}
			}
		}
	}
	return nil
}

// checkQuotaNesting holds the rule that a quota is never larger than one
// enclosing it, for the assignments as they stand.
func (m *Manifest) checkQuotaNesting() error {
	for dir := range m.FolderPolicies {
		over := m.quotasOver(dir)
		if len(over) < 2 || over[0].dir != dir {
			continue
		}
		inner := over[0]
		for _, outer := range over[1:] {
			if inner.policy.QuotaBytes > outer.policy.QuotaBytes {
				return fmt.Errorf(
					"%s would be allowed %s by %q, but it is inside %s, which %q limits to %s — "+
						"a folder's quota cannot be larger than one that encloses it",
					inner.dir, humanBytes(inner.policy.QuotaBytes), inner.policy.Name,
					outer.dir, outer.policy.Name, humanBytes(outer.policy.QuotaBytes))
			}
		}
	}
	return nil
}

// dropFolderPolicies forgets the policy assigned to a folder and to
// everything under it, for a folder that is going.
func (m *Manifest) dropFolderPolicies(dir string) {
	dir = CleanDir(dir)
	for stored := range m.FolderPolicies {
		if underDir(stored, dir) {
			delete(m.FolderPolicies, stored)
		}
	}
	if len(m.FolderPolicies) == 0 {
		m.FolderPolicies = nil
	}
}

// pruneFolderPolicies drops the assignments that name a policy the index no
// longer has, which a merge of two machines' indexes can leave.
func (m *Manifest) pruneFolderPolicies() {
	for dir, id := range m.FolderPolicies {
		if m.StoragePolicies[id] == nil {
			delete(m.FolderPolicies, dir)
		}
	}
	if len(m.FolderPolicies) == 0 {
		m.FolderPolicies = nil
	}
}

// mergeStoragePolicies unions two machines' policies by ID, the one set later
// standing.
func mergeStoragePolicies(local, remote map[string]*StoragePolicy) map[string]*StoragePolicy {
	if len(local) == 0 && len(remote) == 0 {
		return nil
	}
	out := make(map[string]*StoragePolicy, len(local)+len(remote))
	for id, p := range remote {
		out[id] = p
	}
	for id, p := range local {
		if other, ok := out[id]; !ok || !other.UpdatedAt.After(p.UpdatedAt) {
			out[id] = p
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// What a folder is told
// ---------------------------------------------------------------------------

// FolderQuota is one quota standing over a folder, and how full it is.
type FolderQuota struct {
	Dir    string `json:"dir"`
	Policy string `json:"policy"`
	Limit  int64  `json:"limit"`
	Used   int64  `json:"used"`
}

// FolderPolicy is a folder's standing under storage policies: the policy it
// follows and where that was assigned, and every quota that holds for it.
type FolderPolicy struct {
	// ID and Name are the policy the folder follows, and Source the folder
	// it was assigned to — this one, or one above it. Empty when no policy
	// reaches the folder.
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	Source string `json:"source,omitempty"`

	// Accounts and Scheme are the policy's default clouds, pruned to the
	// ones this machine has connected: what an upload here that names none
	// will use. Empty means the vault's default applies.
	Accounts []string `json:"accounts,omitempty"`
	Scheme   string   `json:"scheme,omitempty"`

	// Quotas is every quota a file stored here counts against, nearest
	// folder first. Free is how much more fits before the tightest of them
	// is reached; meaningful only when there are any.
	Quotas []FolderQuota `json:"quotas,omitempty"`
	Free   int64         `json:"free,omitempty"`
}

// folderPolicyLocked is a folder's standing. Nil when no policy reaches it.
// The caller must hold at least the read lock.
func (v *Vault) folderPolicyLocked(m *Manifest, dir string) *FolderPolicy {
	p, source := m.storagePolicyAt(dir)
	if p == nil {
		return nil
	}
	out := &FolderPolicy{ID: p.ID, Name: p.Name, Source: source}
	out.Accounts, out.Scheme = v.policyDefaultsLocked(p)
	quotas := m.quotasOver(dir)
	for i, q := range quotas {
		used := m.bytesUnder(q.dir)
		out.Quotas = append(out.Quotas, FolderQuota{Dir: q.dir, Policy: q.policy.Name, Limit: q.policy.QuotaBytes, Used: used})
		free := q.policy.QuotaBytes - used
		if free < 0 {
			free = 0
		}
		if i == 0 || free < out.Free {
			out.Free = free
		}
	}
	return out
}

// policyDefaultsLocked is a policy's default clouds as an upload can use
// them now: pruned to what is connected, by the rule a disconnect applies to
// the vault's own default.
func (v *Vault) policyDefaultsLocked(p *StoragePolicy) ([]string, string) {
	if len(p.Accounts) == 0 {
		return nil, ""
	}
	return pruneDefaults(p.Accounts, p.Scheme,
		func(id string) bool { _, ok := v.configForLocked(id); return ok })
}

// uploadDefaultsLocked is what an upload into dir starts from when it names
// no accounts: its storage policy's default clouds where it has a policy
// that names some, and the scope's default otherwise.
func (v *Vault) uploadDefaultsLocked(scope Scope, dir string) ([]string, archive.Scheme) {
	if scope.Main() && dir != "" {
		if p, _ := v.manifest.storagePolicyAt(dir); p != nil {
			if accounts, stored := v.policyDefaultsLocked(p); len(accounts) > 0 {
				scheme, err := archive.ParseScheme(stored)
				if stored == "" || err != nil {
					scheme = archive.Scheme{}
				}
				return accounts, scheme
			}
		}
	}
	return v.defaultsForLocked(scope)
}

// FolderStoragePolicy reports the policy a folder follows and the quotas that
// hold for it. Nil when no policy reaches the folder.
func (v *Vault) FolderStoragePolicy(dir string) (*FolderPolicy, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.dataKey == nil {
		return nil, ErrLocked
	}
	return v.folderPolicyLocked(v.manifest, CleanDir(dir)), nil
}

// admitUpload asks, before any bytes leave for a cloud, whether a file of
// this size may be stored in dir. The commit asks again under the write lock,
// which is the answer that counts; this one is what keeps an upload that was
// never going to fit from being scattered first.
func (v *Vault) admitUpload(scope Scope, dir, name string, size int64, overwrite bool) error {
	if !scope.Main() {
		return nil
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.dataKey == nil {
		return ErrLocked
	}
	return admitUploadLocked(v.manifest, dir, name, size, overwrite)
}

// admitUploadLocked is the quota check an upload is held to. A file that
// replaces another of the same name only adds what it is larger by.
func admitUploadLocked(m *Manifest, dir, name string, size int64, overwrite bool) error {
	ledger := m.quotaLedger()
	if ledger == nil {
		return nil
	}
	if overwrite {
		if existing := m.ByPath(JoinPath(dir, name)); existing != nil {
			size -= existing.Size
		}
	}
	return ledger.admit("", dir, size)
}

// ---------------------------------------------------------------------------
// Setting policies
// ---------------------------------------------------------------------------

// StoragePolicyInfo is a policy with the folders it is assigned to.
type StoragePolicyInfo struct {
	StoragePolicy
	Folders []StoragePolicyFolder `json:"folders"`
}

// StoragePolicyFolder is one folder a policy is assigned to, and what it
// holds.
type StoragePolicyFolder struct {
	Dir  string `json:"dir"`
	Used int64  `json:"used"`
}

// StoragePolicies lists the vault's policies by name, each with the folders
// it is assigned to.
func (v *Vault) StoragePolicies() ([]StoragePolicyInfo, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.dataKey == nil {
		return nil, ErrLocked
	}
	m := v.manifest
	out := make([]StoragePolicyInfo, 0, len(m.StoragePolicies))
	byID := map[string]int{}
	for _, p := range m.StoragePolicies {
		out = append(out, StoragePolicyInfo{StoragePolicy: *p.clone(), Folders: []StoragePolicyFolder{}})
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name); a != b {
			return a < b
		}
		return out[i].ID < out[j].ID
	})
	for i := range out {
		byID[out[i].ID] = i
	}
	dirs := make([]string, 0, len(m.FolderPolicies))
	for dir := range m.FolderPolicies {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		if i, ok := byID[m.FolderPolicies[dir]]; ok {
			out[i].Folders = append(out[i].Folders, StoragePolicyFolder{Dir: dir, Used: m.bytesUnder(dir)})
		}
	}
	return out, nil
}

// SetStoragePolicy creates a policy, with an empty id, or changes the one
// named. Everything is checked before anything is written: the default
// clouds as SetDefaults checks them, the replication clouds as
// SetReplication does, and the quota against every folder the policy is
// already assigned to.
//
// A change reaches what is already stored the way the vault's own settings
// do. Default clouds are for uploads from now on; the replication worker
// brings replicas round to the new answer on its own; and a quota smaller
// than what a folder already holds removes nothing — it refuses what would
// add to it.
func (v *Vault) SetStoragePolicy(id string, s StoragePolicySettings) (*StoragePolicy, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return nil, ErrLocked
	}
	m := v.manifest

	var existing *StoragePolicy
	if id != "" {
		if existing = m.StoragePolicies[id]; existing == nil {
			return nil, fmt.Errorf("%w: %s", ErrNoStoragePolicy, id)
		}
	}

	name := strings.TrimSpace(s.Name)
	if name == "" {
		return nil, fmt.Errorf("a storage policy needs a name")
	}
	for _, other := range m.StoragePolicies {
		if other != existing && strings.EqualFold(other.Name, name) {
			return nil, fmt.Errorf("there is already a storage policy called %q", other.Name)
		}
	}
	if s.QuotaBytes < 0 {
		return nil, fmt.Errorf("a quota cannot be negative")
	}

	accounts, scheme, err := v.checkDefaultsLocked(s.Accounts, s.Scheme)
	if err != nil {
		return nil, err
	}

	policy := &StoragePolicy{
		ID:         id,
		Name:       name,
		Accounts:   accounts,
		Scheme:     scheme,
		QuotaBytes: s.QuotaBytes,
		UpdatedAt:  time.Now().UTC(),
	}
	if s.Replicate != nil {
		on := *s.Replicate
		policy.Replicate = &on
	}
	if policy.ID == "" {
		policy.ID = uuid.NewString()
	}

	providers := v.providers
	var moved []string
	if len(s.ReplicaAccounts) > 0 {
		if policy.Replicate != nil && !*policy.Replicate {
			return nil, fmt.Errorf("a policy that does not replicate has no use for replication clouds — clear them, or let it replicate")
		}
		replicaScheme, err := replicaSchemeFor(len(s.ReplicaAccounts), s.ReplicaScheme)
		if err != nil {
			return nil, err
		}
		var ids []string
		if providers, ids, moved, err = v.replicaFoldersLocked(s.ReplicaAccounts, true); err != nil {
			return nil, err
		}
		policy.ReplicaAccounts = ids
		policy.ReplicaDataShards, policy.ReplicaTotalShards = replicaScheme.Data, replicaScheme.Total
	}

	previousProviders := v.providers
	if m.StoragePolicies == nil {
		m.StoragePolicies = map[string]*StoragePolicy{}
	}
	restore := func() {
		if existing != nil {
			m.StoragePolicies[policy.ID] = existing
		} else {
			delete(m.StoragePolicies, policy.ID)
			if len(m.StoragePolicies) == 0 {
				m.StoragePolicies = nil
			}
		}
		v.providers = previousProviders
	}
	m.StoragePolicies[policy.ID] = policy
	if err := m.checkQuotaNesting(); err != nil {
		restore()
		return nil, err
	}
	v.providers = providers
	if err := v.persistLocked(); err != nil {
		restore()
		return nil, err
	}
	for _, accountID := range moved {
		v.forgetLiveReplica(accountID)
	}
	if len(policy.ReplicaAccounts) > 0 {
		// As when the replication policy is set again: whatever a cloud was
		// being rested for may be what was just changed.
		v.replicateMu.Lock()
		v.replicate.rests.reset()
		v.replicateMu.Unlock()
	}
	return policy.clone(), nil
}

// DeleteStoragePolicy removes a policy and unassigns it from every folder
// that had it. Nothing stored is touched: the folders go back to following
// whatever is above them.
func (v *Vault) DeleteStoragePolicy(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return ErrLocked
	}
	m := v.manifest
	policy := m.StoragePolicies[id]
	if policy == nil {
		return fmt.Errorf("%w: %s", ErrNoStoragePolicy, id)
	}
	previousFolders := m.FolderPolicies
	kept := map[string]string{}
	for dir, assigned := range m.FolderPolicies {
		if assigned != id {
			kept[dir] = assigned
		}
	}
	if len(kept) == 0 {
		kept = nil
	}
	m.FolderPolicies = kept
	delete(m.StoragePolicies, id)
	if len(m.StoragePolicies) == 0 {
		m.StoragePolicies = nil
	}
	if err := v.persistLocked(); err != nil {
		if m.StoragePolicies == nil {
			m.StoragePolicies = map[string]*StoragePolicy{}
		}
		m.StoragePolicies[id] = policy
		m.FolderPolicies = previousFolders
		return err
	}
	return nil
}

// AssignStoragePolicy gives a folder a policy, which everything under it
// follows until a nearer folder has one of its own. An empty id takes the
// folder's policy away. Main vault only.
//
// A folder that already holds more than the policy's quota can still be given
// it: nothing is removed, and nothing more goes in until it is back under.
func (v *Vault) AssignStoragePolicy(dir, id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return ErrLocked
	}
	m := v.manifest
	dir = CleanDir(dir)
	if !m.FolderExists(dir) {
		return fmt.Errorf("no such folder: %s", dir)
	}
	if id != "" && m.StoragePolicies[id] == nil {
		return fmt.Errorf("%w: %s", ErrNoStoragePolicy, id)
	}

	previous, had := m.FolderPolicies[dir]
	restore := func() {
		if had {
			if m.FolderPolicies == nil {
				m.FolderPolicies = map[string]string{}
			}
			m.FolderPolicies[dir] = previous
		} else {
			delete(m.FolderPolicies, dir)
			if len(m.FolderPolicies) == 0 {
				m.FolderPolicies = nil
			}
		}
	}
	if id == "" {
		if !had {
			return nil
		}
		delete(m.FolderPolicies, dir)
		if len(m.FolderPolicies) == 0 {
			m.FolderPolicies = nil
		}
	} else {
		if m.FolderPolicies == nil {
			m.FolderPolicies = map[string]string{}
		}
		m.FolderPolicies[dir] = id
		if err := m.checkQuotaNesting(); err != nil {
			restore()
			return err
		}
	}
	if err := v.persistLocked(); err != nil {
		restore()
		return err
	}
	return nil
}

// pruneStoragePoliciesLocked takes a disconnected account out of every
// policy. Default clouds are pruned as the vault's are. Replication clouds
// that no longer make the code they were chosen for are dropped whole, and
// the policy's folders replicate to the vault's replication clouds again —
// narrowing to a code nobody chose is not a top-up's to decide. The caller
// must hold the write lock.
func (v *Vault) pruneStoragePoliciesLocked(surviving map[string]bool) {
	for id, p := range v.manifest.StoragePolicies {
		changed := p.clone()
		touched := false
		if len(p.Accounts) > 0 {
			accounts, scheme := pruneDefaults(p.Accounts, p.Scheme, func(id string) bool { return surviving[id] })
			if len(accounts) != len(p.Accounts) || scheme != p.Scheme {
				changed.Accounts, changed.Scheme, touched = accounts, scheme, true
			}
		}
		for _, account := range p.ReplicaAccounts {
			if !surviving[account] {
				changed.ReplicaAccounts = nil
				changed.ReplicaDataShards, changed.ReplicaTotalShards = 0, 0
				touched = true
				break
			}
		}
		if touched {
			changed.UpdatedAt = time.Now().UTC()
			v.manifest.StoragePolicies[id] = changed
		}
	}
}

// recoveredStoragePolicies is a lost vault's policies as a recovery carries
// them: names, quotas and whether to replicate as they were, and the default
// clouds translated onto the reconnected accounts. The replication clouds
// are not carried — a reconnected account has no replica folder yet, and the
// replication policy they stood in for is set again by hand too.
func recoveredStoragePolicies(policies map[string]*StoragePolicy, newID func(old string) (string, bool)) map[string]*StoragePolicy {
	if len(policies) == 0 {
		return nil
	}
	out := make(map[string]*StoragePolicy, len(policies))
	for id, p := range policies {
		c := p.clone()
		c.ReplicaAccounts, c.ReplicaDataShards, c.ReplicaTotalShards = nil, 0, 0
		translated := make([]string, 0, len(p.Accounts))
		for _, old := range p.Accounts {
			if now, ok := newID(old); ok {
				translated = append(translated, now)
			} else {
				translated = append(translated, "")
			}
		}
		c.Accounts, c.Scheme = pruneDefaults(translated, p.Scheme, func(id string) bool { return id != "" })
		out[id] = c
	}
	return out
}
