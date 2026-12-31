package vault

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/chinmay28/SandHarbor/internal/archive"
	"github.com/chinmay28/SandHarbor/internal/provider"
)

// A replica is a second, independent placement of a stored file.
//
// The parts stay exactly where they are and exactly as they are. A replica is
// the same bytes cut again — under its own archive ID, its own code, and the
// vault's current data key — and scattered into the *replica folders* of the
// accounts the replication policy names. Each of those accounts is one that
// is already connected; the replica folder is a second root on it, kept apart
// from the parts folder by provider.Open (§ provider/replica.go), and the
// folder is the only thing that tells a replica object from a part. Nothing
// on a cloud names the file, and nothing on a replica object says it is one.
//
// Two shapes. With several replication accounts a replica is cut k-of-n like
// anything else, and the same guarantees hold for it. With one account the
// replica is the whole sealed file on that one cloud — archive.WholeCopy —
// which is the one placement in SAND that sets aside "no single account holds
// a file". It is allowed here and nowhere else, because somebody chose it for
// a second copy and was told what it means.
//
// A replica is derived data. Everything about it can be rebuilt from the
// parts, so a recovery drops it and the worker makes it again; and it is
// never the copy a file depends on unless somebody asks to read from it.
//
// A replica cut k-of-n does not wait for all n clouds. One that lands on k
// or more is kept and read like any other; the shards a cloud would not take
// are put on later, cut again from the ones that did land (replicatopup.go).

// Replica is one file's second placement. Immutable once committed: see the
// note on Entry.Replica.
type Replica struct {
	ArchiveID   string  `json:"archive_id"`
	KeyID       string  `json:"key_id,omitempty"`
	Shards      []Shard `json:"shards"`
	DataShards  int     `json:"data_shards"`
	TotalShards int     `json:"total_shards"`
	ChunkSize   int64   `json:"chunk_size"`
	ChunkCount  int     `json:"chunk_count"`

	// Hash is the plaintext hash the replica was cut from. It is the entry's
	// Hash when the entry has one; an entry from before hashes were recorded
	// has none, and then it is the hash of what the parts read back as, which
	// the commit writes onto the entry too (see replicateFile). An overwrite
	// mints a new entry with a new ID (commitUpload), so a replica never has
	// to notice its file's content changing underneath it; what the hash
	// catches is an index whose record of the file is not the file the
	// replica was cut from.
	Hash string `json:"hash"`

	CreatedAt time.Time `json:"created_at"`
}

// Scheme is the code the replica was cut with.
func (r *Replica) Scheme() archive.Scheme {
	return archive.Scheme{Data: r.DataShards, Total: r.TotalShards}
}

// Redundancy reports how many distinct shards the replica still records.
func (r *Replica) Redundancy() int { return distinctShards(r.Shards) }

// Recoverable reports whether enough shards are recorded to rebuild from the
// replica alone.
func (r *Replica) Recoverable() bool { return r.Redundancy() >= r.Scheme().Data }

// ReplicationPolicy is the vault's standing instruction for second copies.
type ReplicationPolicy struct {
	// Accounts are the connected accounts replicas go to, each of which has
	// a replica folder. One account means every replica is a whole copy.
	Accounts []string `json:"accounts"`

	// DataShards and TotalShards are the code a replica is cut with. Equal to
	// 1 and 1 for a single account; otherwise a code SAND writes, as wide as
	// the account list.
	DataShards  int `json:"data_shards"`
	TotalShards int `json:"total_shards"`

	// BytesPerDay is the budget the worker keeps to, in original bytes. Zero
	// means unmetered.
	BytesPerDay int64 `json:"bytes_per_day,omitempty"`

	// Paused stops the worker without forgetting anything.
	Paused bool `json:"paused,omitempty"`

	// Level and LevelAt are the meter (see Pacer), carried so a restart
	// resumes the pace rather than starting on a fresh hour of budget.
	Level   int64     `json:"level,omitempty"`
	LevelAt time.Time `json:"level_at,omitzero"`
}

// Scheme is the code the policy cuts replicas with.
func (p *ReplicationPolicy) Scheme() archive.Scheme {
	return archive.Scheme{Data: p.DataShards, Total: p.TotalShards}
}

// Active reports whether the worker should be making replicas.
func (p *ReplicationPolicy) Active() bool {
	return p != nil && len(p.Accounts) > 0 && !p.Paused
}

func (p *ReplicationPolicy) pacer() *Pacer {
	return &Pacer{Rate: p.BytesPerDay, Level: p.Level, At: p.LevelAt}
}

func (p *ReplicationPolicy) adopt(m *Pacer) { p.Level, p.LevelAt = m.Level, m.At }

func (p *ReplicationPolicy) names(id string) bool {
	for _, a := range p.Accounts {
		if a == id {
			return true
		}
	}
	return false
}

// ReplicaAccount is one account's part in the policy as a caller sets it:
// which account, and where on it replicas go.
type ReplicaAccount struct {
	ID            string `json:"id"`
	ReplicaFolder string `json:"replica_folder"`
}

// ReplicationSettings is what SetReplication takes.
type ReplicationSettings struct {
	Accounts []ReplicaAccount `json:"accounts"`
	// Scheme is "k-of-n", or empty to take the default for the count: the
	// whole copy for one account, and the default family's code otherwise.
	Scheme      archive.Scheme `json:"-"`
	BytesPerDay int64          `json:"bytes_per_day"`
	Paused      bool           `json:"paused"`
}

// ---------------------------------------------------------------------------
// The second root

// replicaSuffix marks a live-provider key as an account opened at its replica
// folder. The live cache is keyed by config ID, and the two roots of one
// account have to be two entries in it; the suffix is how, and accountIDOf
// is the way back. It never reaches the index — a replica's shards name the
// account by its real ID, like a part's do.
const replicaSuffix = "#replicas"

func replicaID(accountID string) string { return accountID + replicaSuffix }

// accountIDOf is the account an ID in the live cache belongs to, whichever
// root it was opened at.
func accountIDOf(liveID string) string { return strings.TrimSuffix(liveID, replicaSuffix) }

// replicaConfig is the config an account is opened with at its replica
// folder: the backend's own folder setting swapped for the replica folder,
// and the ID suffixed so the live cache keeps it apart from the parts root.
func replicaConfig(cfg provider.Config) (provider.Config, error) {
	at, err := cfg.AtRole(provider.Replicas)
	if err != nil {
		return provider.Config{}, err
	}
	at.ID = replicaID(cfg.ID)
	return at, nil
}

// configsAtLocked is configsForLocked at a role: the configs a set of shards
// is read or erased through. At the Replicas role each is the account at its
// replica folder, keyed by the account's real ID so a shard's ProviderID
// still finds it. An account that has lost its replica folder since the
// shard was written is absent, like a disconnected one. The caller must hold
// at least the read lock.
func (v *Vault) configsAtLocked(role provider.Role, shards []Shard) map[string]provider.Config {
	if role != provider.Replicas {
		return v.configsForLocked(shards)
	}
	out := make(map[string]provider.Config, len(shards))
	for _, s := range shards {
		if _, done := out[s.ProviderID]; done {
			continue
		}
		cfg, ok := v.configForLocked(s.ProviderID)
		if !ok {
			continue
		}
		at, err := replicaConfig(cfg)
		if err != nil {
			continue
		}
		out[s.ProviderID] = at
	}
	return out
}

// unsuffix puts the account's real ID on shards a scatter at the replica
// root recorded under the suffixed one.
func unsuffix(shards []Shard) []Shard {
	out := make([]Shard, len(shards))
	for i, s := range shards {
		s.ProviderID = accountIDOf(s.ProviderID)
		out[i] = s
	}
	return out
}

// ---------------------------------------------------------------------------
// The policy

// Replication returns the standing policy, or nil when none is set, and the
// replica folder of every connected account that has one.
func (v *Vault) Replication() (*ReplicationPolicy, map[string]string, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.dataKey == nil {
		return nil, nil, ErrLocked
	}
	folders := map[string]string{}
	for _, cfg := range v.providers {
		if cfg.ReplicaFolder != "" {
			folders[cfg.ID] = cfg.ReplicaFolder
		}
	}
	var policy *ReplicationPolicy
	if p := v.manifest.Replication; p != nil {
		copied := *p
		copied.Accounts = append([]string(nil), p.Accounts...)
		policy = &copied
	}
	return policy, folders, nil
}

// SetReplication sets the policy: which accounts, where on each, how a
// replica is cut, and how much a day. An empty account list clears it.
//
// Clearing, like pausing, leaves every replica on the current key where it
// is — they are read through the folders their accounts keep — and drops the
// ones still sealed under a retired key. With the worker stopped nothing
// would ever re-make those, and a replica is what keeps a retired key, and
// the old password, alive (dropStaleReplicas).
//
// Each account's replica folder is stored on the account itself, where
// provider.Open reads it, and checked there: a folder that could not keep
// replicas apart from parts is refused before anything is written. An account
// that is no longer in the policy keeps its folder, since replicas made
// earlier are still read through it.
func (v *Vault) SetReplication(s ReplicationSettings) error {
	if err := v.setReplication(s); err != nil {
		return err
	}
	if len(s.Accounts) == 0 || s.Paused {
		warnings, err := v.dropStaleReplicas(context.Background())
		v.noteReplicateWarnings(warnings)
		return err
	}
	return nil
}

// setReplication is SetReplication's one write: the policy and the folders,
// all checked first and applied together.
func (v *Vault) setReplication(s ReplicationSettings) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return ErrLocked
	}

	if len(s.Accounts) == 0 {
		if v.manifest.Replication == nil {
			return nil
		}
		previous := v.manifest.Replication
		v.manifest.Replication = nil
		if err := v.persistLocked(); err != nil {
			v.manifest.Replication = previous
			return err
		}
		return nil
	}

	if err := distinctReplicaAccounts(s.Accounts); err != nil {
		return err
	}
	scheme, err := replicaSchemeFor(len(s.Accounts), s.Scheme)
	if err != nil {
		return err
	}
	if s.BytesPerDay < 0 {
		return fmt.Errorf("the daily budget cannot be negative")
	}
	updated, ids, _, err := v.replicaFoldersLocked(s.Accounts, false)
	if err != nil {
		return err
	}

	previousProviders, previousPolicy := v.providers, v.manifest.Replication
	policy := &ReplicationPolicy{
		Accounts:    ids,
		DataShards:  scheme.Data,
		TotalShards: scheme.Total,
		BytesPerDay: s.BytesPerDay,
		Paused:      s.Paused,
	}
	if previousPolicy != nil {
		// The meter carries over: a new budget is a new rate on the same
		// level, not a fresh hour of it.
		policy.Level, policy.LevelAt = previousPolicy.Level, previousPolicy.LevelAt
	}
	v.providers = updated
	v.manifest.Replication = policy
	if err := v.persistLocked(); err != nil {
		v.providers, v.manifest.Replication = previousProviders, previousPolicy
		return err
	}
	// An account whose replica folder moved is an account whose live replica
	// root points at the old one.
	for _, cfg := range updated {
		v.forgetLiveReplica(cfg.ID)
	}
	// And a policy set again is a reason to ask every cloud again: whatever
	// one was being rested for may be what was just changed.
	v.replicateMu.Lock()
	v.replicate.rests.reset()
	v.replicateMu.Unlock()
	return nil
}

// distinctReplicaAccounts refuses a list of replication clouds that names one
// twice.
func distinctReplicaAccounts(accounts []ReplicaAccount) error {
	seen := map[string]bool{}
	for _, a := range accounts {
		if seen[a.ID] {
			return fmt.Errorf("%s is listed twice — every shard of a replica goes to a different account", a.ID)
		}
		seen[a.ID] = true
	}
	return nil
}

// replicaSchemeFor settles the code replicas are cut with for a number of
// replication clouds: the one named, or with none named the whole copy for
// one cloud and the default family's code otherwise.
func replicaSchemeFor(accounts int, scheme archive.Scheme) (archive.Scheme, error) {
	if scheme == (archive.Scheme{}) {
		if accounts == 1 {
			scheme = archive.WholeCopy
		} else {
			var err error
			if scheme, err = SchemeFor(accounts); err != nil {
				return scheme, err
			}
		}
	}
	switch {
	case accounts == 1 && !scheme.IsWholeCopy():
		return scheme, fmt.Errorf("one replication cloud holds the whole copy; %s needs %d clouds", scheme, scheme.Total)
	case accounts > 1 && scheme.IsWholeCopy():
		return scheme, fmt.Errorf("a whole copy goes to one cloud; choose a code for %d", accounts)
	case !scheme.IsWholeCopy():
		if err := scheme.Check(); err != nil {
			return scheme, err
		}
		if scheme.Total != accounts {
			return scheme, fmt.Errorf("%s names %d clouds and %d were chosen", scheme, scheme.Total, accounts)
		}
	}
	return scheme, nil
}

// replicaFoldersLocked checks a list of replication clouds and works out the
// accounts as they would stand with each one's replica folder set: the
// configs to store, the IDs in the order given, and which accounts' folders
// changed. Nothing is written — the caller stores the configs with whatever
// else it is setting, in one write.
//
// Every account is checked, and every folder validated against its own parts
// folder and reached, before anything is returned: a half-applied list would
// name an account that refused its folder.
//
// keep lets an account that already has a replica folder be named without
// one, and leaves a folder that is not changing unpinged — which is what a
// storage policy naming clouds the replication policy already set up wants.
// The caller must hold the write lock.
func (v *Vault) replicaFoldersLocked(accounts []ReplicaAccount, keep bool) ([]provider.Config, []string, []string, error) {
	if err := distinctReplicaAccounts(accounts); err != nil {
		return nil, nil, nil, err
	}

	ids := make([]string, 0, len(accounts))
	var moved []string
	updated := make([]provider.Config, len(v.providers))
	copy(updated, v.providers)
	for _, a := range accounts {
		idx := -1
		for i, cfg := range updated {
			if cfg.ID == a.ID {
				idx = i
			}
		}
		if idx < 0 {
			return nil, nil, nil, fmt.Errorf("no connected account with id %s", a.ID)
		}
		cfg := updated[idx]
		had := cfg.ReplicaFolder
		cfg.ReplicaFolder = strings.TrimSpace(a.ReplicaFolder)
		if cfg.ReplicaFolder == "" && keep {
			cfg.ReplicaFolder = had
		}
		if cfg.ReplicaFolder == "" {
			return nil, nil, nil, fmt.Errorf("%s needs a replica folder", cfg.Name)
		}
		ids = append(ids, a.ID)
		if keep && cfg.ReplicaFolder == had {
			continue
		}
		if err := cfg.Validate(); err != nil {
			return nil, nil, nil, err
		}
		// Reached at its replica root the way AddProvider reaches an account
		// at its parts root. A backend creates its folder on Ping and only
		// there — a local folder's Put refuses a root that is not there, so
		// a replica folder nobody has Pinged would take no replica.
		at, err := replicaConfig(cfg)
		if err != nil {
			return nil, nil, nil, err
		}
		live, err := v.newLiveProvider(at)
		if err != nil {
			return nil, nil, nil, err
		}
		pingCtx, cancel := context.WithTimeout(context.Background(), pingBudget(live))
		err = live.Ping(pingCtx)
		cancel()
		closeProvider(live)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s's replica folder does not answer: %w", cfg.Name, err)
		}
		updated[idx] = cfg
		moved = append(moved, a.ID)
	}
	return updated, ids, moved, nil
}

// forgetLiveReplica drops the replica-root instance of one account from the
// live cache, leaving the parts root alone.
func (v *Vault) forgetLiveReplica(accountID string) {
	v.liveMu.Lock()
	dropped := v.live[replicaID(accountID)]
	delete(v.live, replicaID(accountID))
	v.liveMu.Unlock()
	closeProvider(dropped)
}

// pruneReplicationLocked takes a disconnected account out of the policy.
// What is left may no longer be a policy at all — 2-of-3 has nothing to say
// about two accounts — and then the policy goes rather than quietly narrowing
// to something nobody chose. The caller must hold the write lock.
func (v *Vault) pruneReplicationLocked(surviving map[string]bool) {
	p := v.manifest.Replication
	if p == nil {
		return
	}
	kept := p.Accounts[:0:0]
	for _, id := range p.Accounts {
		if surviving[id] {
			kept = append(kept, id)
		}
	}
	if len(kept) == len(p.Accounts) {
		return
	}
	if len(kept) != p.TotalShards {
		v.manifest.Replication = nil
		return
	}
	p.Accounts = kept
}

// ---------------------------------------------------------------------------
// What replicates

// SetReplicate says whether a folder, or one file, is replicated. A folder's
// answer is inherited by everything under it until a nearer folder or a file
// says otherwise; nil puts a folder or file back to inheriting. Main vault
// only: a replica is a main-vault placement.
func (v *Vault) SetReplicate(path string, enabled *bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return ErrLocked
	}
	m := v.manifest

	if e := m.ByPath(path); e != nil {
		previous := e.Replicate
		e.Replicate = enabled
		if err := v.persistLocked(); err != nil {
			e.Replicate = previous
			return err
		}
		return nil
	}

	dir := CleanDir(path)
	if dir != "/" && !m.FolderExists(dir) {
		return fmt.Errorf("no such file or folder: %s", path)
	}
	previous, had := m.ReplicatedFolders[dir]
	if enabled == nil {
		delete(m.ReplicatedFolders, dir)
		if len(m.ReplicatedFolders) == 0 {
			m.ReplicatedFolders = nil
		}
	} else {
		if m.ReplicatedFolders == nil {
			m.ReplicatedFolders = map[string]bool{}
		}
		m.ReplicatedFolders[dir] = *enabled
	}
	if err := v.persistLocked(); err != nil {
		if had {
			if m.ReplicatedFolders == nil {
				m.ReplicatedFolders = map[string]bool{}
			}
			m.ReplicatedFolders[dir] = previous
		} else {
			delete(m.ReplicatedFolders, dir)
		}
		return err
	}
	return nil
}

// FolderReplicate is a folder's standing on replication: whether files in it
// replicate, and which folder said so.
type FolderReplicate struct {
	Enabled bool   `json:"enabled"`
	Source  string `json:"source,omitempty"`
	// Policy names the storage policy that gave the answer, when it was one
	// and not the folder's own setting.
	Policy string `json:"policy,omitempty"`
}

// folderReplicateLocked walks up from dir to the nearest folder with an
// answer: one said for the folder itself, or failing that one its storage
// policy gives (storagepolicy.go). The caller must hold at least the read
// lock.
func folderReplicateLocked(m *Manifest, dir string) FolderReplicate {
	if len(m.ReplicatedFolders) == 0 && len(m.FolderPolicies) == 0 {
		return FolderReplicate{}
	}
	for at := CleanDir(dir); ; {
		if on, ok := m.ReplicatedFolders[at]; ok {
			return FolderReplicate{Enabled: on, Source: at}
		}
		if p := m.assignedPolicy(at); p != nil && p.Replicate != nil {
			return FolderReplicate{Enabled: *p.Replicate, Source: at, Policy: p.Name}
		}
		if at == "/" {
			return FolderReplicate{}
		}
		if idx := strings.LastIndex(at, "/"); idx <= 0 {
			at = "/"
		} else {
			at = at[:idx]
		}
	}
}

// replicatedLocked reports whether a file is meant to have a replica: its
// own say if it has one, and its folder's otherwise.
func replicatedLocked(m *Manifest, e *Entry) bool {
	if e.Replicate != nil {
		return *e.Replicate
	}
	return folderReplicateLocked(m, e.Dir).Enabled
}

// replicatedFoldersUnder reports, for each of dir's subfolders, whether files
// in it replicate — only the ones that do, so a vault with none carries
// nothing. The caller must hold at least the read lock.
func replicatedFoldersUnder(m *Manifest, folders []string) map[string]bool {
	if len(m.ReplicatedFolders) == 0 && len(m.FolderPolicies) == 0 {
		return nil
	}
	out := map[string]bool{}
	for _, f := range folders {
		if folderReplicateLocked(m, f).Enabled {
			out[f] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ---------------------------------------------------------------------------
// Which clouds a file's replica goes to

// replicaTargets answers, file by file, which policy a replica is held to:
// the vault's replication policy, or that policy with its clouds and code
// swapped for the ones the file's storage policy names (storagepolicy.go).
// The pace, the pause and the meter are always the vault's — a storage
// policy says where, not how fast.
//
// It remembers its answers by folder, so a pass over the whole index asks
// each folder once. Made under the lock and not kept past it.
type replicaTargets struct {
	m        *Manifest
	base     *ReplicationPolicy
	byDir    map[string]*ReplicationPolicy
	byPolicy map[string]*ReplicationPolicy
}

// replicaTargetsLocked is the answers as the index stands. The caller must
// hold at least the read lock.
func (v *Vault) replicaTargetsLocked() *replicaTargets {
	return &replicaTargets{m: v.manifest, base: v.manifest.Replication}
}

// of is the policy one file's replica is held to. Nil when the vault has no
// replication policy: a storage policy's clouds stand in for the vault's,
// and with nothing set up there is nothing to stand in for.
func (t *replicaTargets) of(e *Entry) *ReplicationPolicy {
	if t.base == nil || len(t.m.FolderPolicies) == 0 {
		return t.base
	}
	if p, ok := t.byDir[e.Dir]; ok {
		return p
	}
	target := t.base
	if sp, _ := t.m.storagePolicyAt(e.Dir); sp != nil && len(sp.ReplicaAccounts) > 0 {
		derived, ok := t.byPolicy[sp.ID]
		if !ok {
			copied := *t.base
			copied.Accounts = append([]string(nil), sp.ReplicaAccounts...)
			copied.DataShards, copied.TotalShards = sp.ReplicaDataShards, sp.ReplicaTotalShards
			derived = &copied
			if t.byPolicy == nil {
				t.byPolicy = map[string]*ReplicationPolicy{}
			}
			t.byPolicy[sp.ID] = derived
		}
		target = derived
	}
	if t.byDir == nil {
		t.byDir = map[string]*ReplicationPolicy{}
	}
	t.byDir[e.Dir] = target
	return target
}

// ---------------------------------------------------------------------------
// Whether a replica is current

// replicaFitsLocked reports whether a file's replica is one the policy would
// make now, give or take shards that have not landed: cut from the file as it
// is, with the policy's code, sealed under the current key, on the policy's
// accounts and nowhere else, and holding enough shards to be read. One that
// fits is never made again — at worst it is short, and a short replica is
// topped up (replicatopup.go). One that does not is made again, and the old
// one erased once the new one is committed, so a file is never without one in
// between.
func (v *Vault) replicaFitsLocked(e *Entry, p *ReplicationPolicy) bool {
	r := e.Replica
	if r == nil || p == nil {
		return false
	}
	// An entry with no hash is a file from before hashes were recorded, or
	// one a conversion or a re-encryption left without one. Nothing can
	// change its content under the same ID — an overwrite mints a new entry
	// — so whatever its replica was cut from is what it still holds, and
	// requiring the replica's hash to equal "" would make it a replica to
	// remake on every step, forever.
	if e.Hash != "" && r.Hash != e.Hash {
		return false
	}
	if r.KeyID != v.dataKeyID {
		return false
	}
	if r.DataShards != p.DataShards || r.TotalShards != p.TotalShards {
		return false
	}
	if !r.Recoverable() {
		return false
	}
	for _, s := range r.Shards {
		if !p.names(s.ProviderID) {
			return false
		}
	}
	return true
}

// replicaCurrentLocked reports whether a file's replica is exactly the one
// the policy asks for: one that fits, with every shard on its cloud. Nothing
// is left to do for it.
func (v *Vault) replicaCurrentLocked(e *Entry, p *ReplicationPolicy) bool {
	return v.replicaFitsLocked(e, p) && e.Replica.Redundancy() >= e.Replica.TotalShards
}

// ---------------------------------------------------------------------------
// The worker
//
// Two kinds of work, and several files of it at once.
//
// Making a replica is the whole job: the parts come down, the bytes are cut
// again and go out to the policy's clouds. It does not need all of them. A
// replica is k-of-n like anything else, so one that lands on k or more is
// committed as it stands — readable, and a shard or two short — rather than
// thrown away because one cloud would not take its share. A cloud that keeps
// refusing is rested (replicarest.go) so the files behind it are not each
// held up finding that out.
//
// Topping up is the catching up: a short replica gets the shards it is
// missing cut again from the ones it has and written to the clouds that owe
// them, once those are taking writes. Replicas still to be made go first — a
// file with no second copy is worse off than one a shard short of a full one.
//
// Abreast as an import is (ingestBounds): as many files as the machine is set
// to, weighing between them no more than one upload window, so a folder of
// photographs is not one round trip at a time and a film still goes through
// with nothing beside it.

// replicateRetryAfter is how long a file that would not replicate is left
// alone before being tried again.
const replicateRetryAfter = time.Hour

// replicateBusyWait is how long a caller is told to wait when every slot is
// taken by a file already moving.
const replicateBusyWait = 30 * time.Second

// replicateFileTimeout bounds one file, as generously as a re-encryption's.
const replicateFileTimeout = 12 * time.Hour

const maxReplicateWarnings = 20

// replicateMemory is what the worker keeps between steps and tells nobody
// to persist: which files to leave alone for a while, what went wrong, which
// clouds are being rested, and what is moving right now.
type replicateMemory struct {
	skip     map[string]time.Time
	warnings []string
	rests    accountRests

	// active is the files in hand, by entry ID, and seq numbers them in the
	// order they were taken up.
	active map[string]*replicateJob
	seq    int
}

// replicateJob is one file the worker has taken up. Everything but done and
// of is settled when it is claimed; those two move under replicateMu.
type replicateJob struct {
	id    string
	path  string
	seq   int
	size  int64 // the file's, which is what it weighs against the window
	cost  int64 // what the meter was charged for it
	topUp bool

	done, of int64
}

// ReplicateStep is what one turn of the worker did.
type ReplicateStep struct {
	// Idle means nothing is waiting: every replicated file has a current
	// replica, or the policy is off.
	Idle bool `json:"idle"`
	// Wait is how long until the next step is worth taking, when the meter
	// said not now, every slot is busy, or what is left is waiting on a
	// cloud.
	Wait time.Duration `json:"-"`
	// Done means a replica was made, or topped up, for Path; Bytes is what
	// it came to against the daily budget.
	Done  bool   `json:"done"`
	Path  string `json:"path,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
	// Short says the replica is readable but still missing a shard a cloud
	// would not take, which a later step puts on. ToppedUp says this step
	// was one of those.
	Short    bool   `json:"short,omitempty"`
	ToppedUp bool   `json:"topped_up,omitempty"`
	Warning  string `json:"warning,omitempty"`
}

// replicaGap is one shard a replica is missing, and the policy account that
// should be holding it.
type replicaGap struct {
	part      int
	accountID string
}

// replicaGaps pairs the shards a replica does not record with the policy's
// accounts that hold none of it, lowest shard with first account. A replica
// keeps one shard to an account, so the two lists are the same length unless
// the policy has changed under it; whichever is shorter bounds the answer.
func replicaGaps(r *Replica, accounts []string) []replicaGap {
	held := map[int]bool{}
	on := map[string]bool{}
	for _, s := range r.Shards {
		held[s.Part] = true
		on[s.ProviderID] = true
	}
	var free []string
	for _, id := range accounts {
		if !on[id] {
			free = append(free, id)
		}
	}
	var gaps []replicaGap
	for part := 1; part <= r.TotalShards && len(gaps) < len(free); part++ {
		if !held[part] {
			gaps = append(gaps, replicaGap{part: part, accountID: free[len(gaps)]})
		}
	}
	return gaps
}

// awakeGaps is the gaps whose account is not being rested.
func awakeGaps(gaps []replicaGap, resting map[string]string) []replicaGap {
	out := gaps[:0:0]
	for _, g := range gaps {
		if _, rested := resting[g.accountID]; !rested {
			out = append(out, g)
		}
	}
	return out
}

// replicatePick is what the worker would take up next.
type replicatePick struct {
	entry *Entry
	topUp bool
	cost  int64

	// idle means nothing is waiting at all. With no entry and idle false,
	// everything waiting is in hand already, being left alone, or waiting on
	// a rested cloud, and wait is how long until that may have changed.
	idle bool
	wait time.Duration
}

// nextReplicateLocked picks the next file to work on: the smallest one
// wanting a replica made, and when none can be started, the smallest short
// replica that can be topped up. Passed over are the files in hand, the ones
// being left alone, and the ones a rested cloud stands in the way of:
//
//   - a top-up whose every missing shard belongs on a rested cloud;
//   - a replica to make when so many clouds are resting that it could not
//     land on k of them;
//   - a replica to make again when the file's present one holds more shards
//     than the new one could land on — it would be refused in favour of the
//     one already there (replicateFile), for the price of a whole copy.
//
// The caller must hold mu and replicateMu.
func (v *Vault) nextReplicateLocked(now time.Time) replicatePick {
	p := v.manifest.Replication
	if !p.Active() {
		return replicatePick{idle: true}
	}
	mem := &v.replicate
	resting := mem.rests.resting(now)
	targets := v.replicaTargetsLocked()
	// How many of a policy's clouds are taking writes, worked out once for
	// each of the few policies there are.
	reach := map[*ReplicationPolicy]int{}
	reachableOf := func(p *ReplicationPolicy) int {
		n, ok := reach[p]
		if !ok {
			n = replicaReach(p, resting)
			reach[p] = n
		}
		return n
	}

	var best *Entry
	var bestTopUp bool
	var bestCost int64
	waiting := false
	for _, e := range v.manifest.Entries {
		if !replicatedLocked(v.manifest, e) {
			continue
		}
		// The file's own clouds from here on: its storage policy's, or the
		// vault's.
		p := targets.of(e)
		if v.replicaCurrentLocked(e, p) {
			continue
		}
		reachable := reachableOf(p)
		waiting = true
		if mem.active[e.ID] != nil {
			continue
		}
		if until, ok := mem.skip[e.ID]; ok && now.Before(until) {
			continue
		}

		topUp, cost, ok := v.replicaWorkLocked(e, p, resting, reachable)
		if !ok {
			continue
		}

		switch {
		case best == nil:
		case topUp != bestTopUp:
			if topUp {
				continue
			}
		case e.Size >= best.Size:
			continue
		}
		best, bestTopUp, bestCost = e, topUp, cost
	}

	if best != nil {
		return replicatePick{entry: best, topUp: bestTopUp, cost: bestCost}
	}
	if !waiting {
		return replicatePick{idle: true}
	}
	wait := replicateRetryAfter / 4
	if until, ok := mem.rests.wakes(now); ok && until.Sub(now) < wait {
		wait = until.Sub(now)
	}
	return replicatePick{wait: wait}
}

// replicaReach is how many of a policy's clouds are taking writes: all of
// them, less the ones being rested.
func replicaReach(p *ReplicationPolicy, resting map[string]string) int {
	n := p.TotalShards
	for _, id := range p.Accounts {
		if _, rested := resting[id]; rested {
			n--
		}
	}
	return n
}

// replicaWorkLocked judges what a file without a current replica needs, and
// whether it can be started now. A replica that fits is honoured: only the
// shards it is missing are put on, and it is never made again. One that does
// not fit is made whole. ok is false when a rested cloud stands in the way —
// see nextReplicateLocked for the three cases. reachable is replicaReach of
// the policy. The caller must hold mu.
func (v *Vault) replicaWorkLocked(e *Entry, p *ReplicationPolicy, resting map[string]string, reachable int) (topUp bool, cost int64, ok bool) {
	if v.replicaFitsLocked(e, p) {
		gaps := awakeGaps(replicaGaps(e.Replica, p.Accounts), resting)
		if len(gaps) == 0 {
			return false, 0, false
		}
		// One shard is a k-th of the file, and a whole replica — n of
		// them — is charged as the file's size.
		return true, e.Size * int64(len(gaps)) / int64(p.TotalShards), true
	}
	if reachable < p.DataShards {
		return false, 0, false
	}
	if r := e.Replica; r != nil && r.Recoverable() && r.Redundancy() > reachable {
		return false, 0, false
	}
	return false, e.Size, true
}

// claimReplicate takes up the next file, if there is one, the window has
// room for it and the budget allows it. With no job the step says why: idle,
// or how long to wait.
func (v *Vault) claimReplicate(now time.Time) (*replicateJob, ReplicateStep, error) {
	slots, budget := v.ingestBounds()

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return nil, ReplicateStep{}, ErrLocked
	}
	v.replicateMu.Lock()
	defer v.replicateMu.Unlock()
	mem := &v.replicate

	pick := v.nextReplicateLocked(now)
	if pick.idle {
		return nil, ReplicateStep{Idle: true}, nil
	}
	if pick.entry == nil {
		if len(mem.active) > 0 && pick.wait > replicateBusyWait {
			pick.wait = replicateBusyWait
		}
		return nil, ReplicateStep{Wait: pick.wait}, nil
	}

	// The window: so many files, weighing so much between them, and a file
	// past that weight with nothing beside it.
	if n := len(mem.active); n > 0 {
		var weight int64
		for _, job := range mem.active {
			weight += job.size
		}
		if n >= slots || weight+pick.entry.Size > budget {
			return nil, ReplicateStep{Wait: replicateBusyWait}, nil
		}
	}

	policy := v.manifest.Replication
	meter := policy.pacer()
	ready, wait := meter.Ready(now)
	policy.adopt(meter)
	if !ready {
		return nil, ReplicateStep{Wait: wait}, nil
	}
	meter.Spend(now, pick.cost)
	policy.adopt(meter)

	mem.seq++
	job := &replicateJob{
		id:    pick.entry.ID,
		path:  pick.entry.Path(),
		seq:   mem.seq,
		size:  pick.entry.Size,
		cost:  pick.cost,
		topUp: pick.topUp,
	}
	if mem.active == nil {
		mem.active = map[string]*replicateJob{}
	}
	mem.active[job.id] = job
	return job, ReplicateStep{}, nil
}

// runReplicate does a claimed job and lets go of it. now is the moment the
// job was claimed at, by the caller's clock; what happens later is dated from
// it by how long the work took, so a caller that supplies its own clock is
// not mixed with the wall's.
func (v *Vault) runReplicate(ctx context.Context, job *replicateJob, now time.Time) (ReplicateStep, error) {
	started := time.Now()
	at := func() time.Time { return now.Add(time.Since(started)) }

	fileCtx, cancel := context.WithTimeout(ctx, replicateFileTimeout)
	defer cancel()
	progress := func(done, size int64) {
		v.replicateMu.Lock()
		job.done, job.of = done, size
		v.replicateMu.Unlock()
	}

	var out replicaOutcome
	var err error
	if job.topUp {
		out, err = v.topUpReplica(fileCtx, job.id, at, progress)
	} else {
		out, err = v.replicateFile(fileCtx, job.id, at, progress)
	}

	v.replicateMu.Lock()
	delete(v.replicate.active, job.id)
	v.replicateMu.Unlock()

	if err == nil && out.made {
		return ReplicateStep{
			Done: true, Path: job.path, Bytes: job.cost,
			Short: out.short, ToppedUp: job.topUp,
			Warning: strings.Join(out.warnings, "; "),
		}, nil
	}

	// Deleted while it was being chosen, or would not replicate: either way
	// the budget was not spent on it.
	v.mu.Lock()
	if p := v.manifest.Replication; p != nil {
		meter := p.pacer()
		meter.Refund(now, job.cost)
		p.adopt(meter)
		if err != nil {
			_ = v.persistLocked()
		}
	}
	v.mu.Unlock()

	if err == nil {
		return ReplicateStep{}, nil
	}
	if errors.Is(err, ErrLocked) || ctx.Err() != nil {
		return ReplicateStep{}, err
	}
	warning := fmt.Sprintf("%s: %v", job.path, err)
	v.replicateMu.Lock()
	if v.replicate.skip == nil {
		v.replicate.skip = map[string]time.Time{}
	}
	v.replicate.skip[job.id] = at().Add(replicateRetryAfter)
	v.replicateMu.Unlock()
	v.noteReplicateWarnings([]string{warning})
	return ReplicateStep{Path: job.path, Warning: warning}, nil
}

// ReplicateStep makes one replica, or tops one up, if one is wanted, the
// window has room and the budget allows. It may be called from several
// goroutines at once — each call takes up a different file — and is what
// ReplicateRun is made of.
func (v *Vault) ReplicateStep(ctx context.Context, now time.Time) (ReplicateStep, error) {
	job, step, err := v.claimReplicate(now)
	if err != nil || job == nil {
		return step, err
	}
	return v.runReplicate(ctx, job, now)
}

// ReplicateRunOptions is what a run of the worker may be told.
type ReplicateRunOptions struct {
	// Clock is the time the meter and the rests are read against. Nil is
	// time.Now.
	Clock func() time.Time

	// OnStep is called, from the goroutine that called ReplicateRun, for
	// every file that was worked on: made, topped up, or tried and left
	// with a warning.
	OnStep func(ReplicateStep)

	// Continue is asked before each file is taken up. False stops the run
	// taking up more; the files in hand are finished. Nil is always true.
	Continue func() bool
}

// ReplicateRun is the worker's loop: it keeps as many files in hand as the
// window allows, taking up another as each one finishes, until nothing more
// can be started — and returns once the last one in hand is done.
//
// What it returns is why it stopped, as a step: Idle when every replicated
// file has a current replica, a Wait when the budget or a rested cloud says
// later, and neither when Continue said stop. The error is the vault being
// locked or ctx ending, either of which stops it taking up files; it still
// waits for the ones in hand, which end promptly on a cancelled ctx.
//
// The server calls it on a tick while the vault is unlocked, and the CLI
// calls it in a loop of its own.
func (v *Vault) ReplicateRun(ctx context.Context, opts ReplicateRunOptions) (ReplicateStep, error) {
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}

	type result struct {
		step ReplicateStep
		err  error
	}
	results := make(chan result)
	running := 0

	var last ReplicateStep
	var stopped error
	halted := false
	for {
		for stopped == nil && !halted {
			if err := ctx.Err(); err != nil {
				stopped = err
				break
			}
			if opts.Continue != nil && !opts.Continue() {
				halted, last = true, ReplicateStep{}
				break
			}
			now := clock()
			job, step, err := v.claimReplicate(now)
			if err != nil {
				stopped = err
				break
			}
			if job == nil {
				last = step
				break
			}
			running++
			go func() {
				step, err := v.runReplicate(ctx, job, now)
				results <- result{step, err}
			}()
		}
		if running == 0 {
			return last, stopped
		}

		r := <-results
		running--
		if r.err != nil {
			if stopped == nil {
				stopped = r.err
			}
			continue
		}
		if opts.OnStep != nil && (r.step.Done || r.step.Warning != "") {
			opts.OnStep(r.step)
		}
	}
}

// noteReplicateWarnings keeps the latest few things that went wrong around
// replicas where ReplicationStatus shows them, dropping the oldest.
func (v *Vault) noteReplicateWarnings(warnings []string) {
	if len(warnings) == 0 {
		return
	}
	v.replicateMu.Lock()
	defer v.replicateMu.Unlock()
	v.replicate.warnings = append(v.replicate.warnings, warnings...)
	if len(v.replicate.warnings) > maxReplicateWarnings {
		v.replicate.warnings = v.replicate.warnings[len(v.replicate.warnings)-maxReplicateWarnings:]
	}
}

// restingReplicaAccounts is the replication clouds being left out at now,
// each with why.
func (v *Vault) restingReplicaAccounts(now time.Time) map[string]string {
	v.replicateMu.Lock()
	defer v.replicateMu.Unlock()
	resting := v.replicate.rests.resting(now)
	for id, reason := range resting {
		resting[id] = "left out for now, having refused: " + reason
	}
	return resting
}

// noteReplicaWrites tells the rests what a round of writes to the replica
// folders came to: the accounts that took a shard, and the shards that were
// refused. A shard that was never sent says nothing new about its account.
func (v *Vault) noteReplicaWrites(now time.Time, landed []Shard, failures []ShardFailure) {
	v.replicateMu.Lock()
	defer v.replicateMu.Unlock()
	for _, f := range failures {
		if !f.Skipped {
			v.replicate.rests.failed(f.AccountID, f.Reason, now)
		}
	}
	for _, s := range landed {
		v.replicate.rests.succeeded(accountIDOf(s.ProviderID))
	}
}

// replicaOutcome is what making or topping up one replica came to. made
// false with no error is nothing to do: the file is gone, or its replica
// needs nothing after all.
type replicaOutcome struct {
	made     bool
	short    bool
	warnings []string
}

// replicateFile makes one file's replica: the parts are read back, the bytes
// cut again under the policy's code and the current key, and scattered into
// the replica folders of the policy's accounts. The index moves in one write
// once the shards have landed, and the previous replica, if there was one,
// is erased after that — so at no point is the file without a replica it
// had, and a failure anywhere leaves the index exactly as it was.
//
// A cloud being rested is sent nothing, and a cloud that refuses is not
// waited for: a replica that landed on enough clouds to be read is kept, a
// shard or more short, for a later step to top up. The one exception is a
// file whose present replica holds more shards than the new one managed —
// that one is the better copy, so the new one is erased and the file left
// alone for a while.
//
// at is the time now, by the clock the rests are kept on.
func (v *Vault) replicateFile(ctx context.Context, id string, at func() time.Time, progress func(done, size int64)) (replicaOutcome, error) {
	v.mu.RLock()
	if v.dataKey == nil {
		v.mu.RUnlock()
		return replicaOutcome{}, ErrLocked
	}
	entry := v.manifest.ByID(id)
	if entry == nil {
		v.mu.RUnlock()
		return replicaOutcome{}, nil
	}
	policy := v.replicaTargetsLocked().of(entry)
	if !policy.Active() || v.replicaFitsLocked(entry, policy) {
		v.mu.RUnlock()
		return replicaOutcome{}, nil
	}
	stale := *entry
	stale.Shards = append([]Shard(nil), entry.Shards...)
	accounts := append([]string(nil), policy.Accounts...)
	scheme := policy.Scheme()
	v.mu.RUnlock()

	placed, err := v.rescatter(ctx, MainScope, &stale, spread{
		preferred: accounts,
		exact:     true,
		scheme:    scheme,
		role:      provider.Replicas,
		resting:   v.restingReplicaAccounts(at()),
	}, ReadParts, progress)
	defer v.releaseDataKey(placed.keyID)
	v.noteReplicaWrites(at(), placed.shards, placed.failures)
	if err != nil {
		return replicaOutcome{warnings: placed.warnings}, err
	}
	// A scatter at the replica root records shards under the suffixed IDs
	// its configs carried. The index names accounts by their real IDs.
	placed.shards = unsuffix(placed.shards)
	fresh := &Replica{
		ArchiveID:   placed.archiveID,
		KeyID:       placed.keyID,
		Shards:      placed.shards,
		DataShards:  placed.scheme.Data,
		TotalShards: placed.scheme.Total,
		ChunkSize:   placed.chunkSize,
		ChunkCount:  placed.chunkCount,
		Hash:        stale.Hash,
		CreatedAt:   time.Now().UTC(),
	}
	if fresh.Hash == "" {
		fresh.Hash = hexHash(placed.originalHash)
	}
	stored := distinctShards(fresh.Shards)
	out := replicaOutcome{short: stored < fresh.TotalShards, warnings: placed.warnings}
	discard := func() []string {
		return append(out.warnings, v.deleteReplicaShards(context.WithoutCancel(ctx), fresh)...)
	}

	v.mu.Lock()
	if err := v.placedKeyHeldLocked(placed.keyID); err != nil {
		v.mu.Unlock()
		return replicaOutcome{warnings: discard()}, err
	}
	current := v.manifest.ByID(id)
	if current == nil || current.Hash != stale.Hash {
		// Deleted or overwritten while the copy was being made. What was
		// written answers to bytes nothing points at any more.
		v.mu.Unlock()
		return replicaOutcome{warnings: discard()}, nil
	}
	previous := current.Replica
	if out.short && previous != nil && previous.Recoverable() && previous.Redundancy() > stored {
		// The file has a replica already, and it is on more clouds than this
		// one reached. Swapping it for a shorter one would be trading the
		// better copy for the newer one.
		v.mu.Unlock()
		return replicaOutcome{warnings: discard()}, fmt.Errorf(
			"stored only %d of the %d shards the replica calls for, and the replica the file already has holds %d, so that one was kept; %s",
			stored, fresh.TotalShards, previous.Redundancy(), strings.Join(placed.warnings, "; "))
	}
	previousHash := current.Hash
	current.Replica = fresh
	if current.Hash == "" {
		// The index never recorded this file's hash, and the replica has
		// just been cut from one that can be trusted: a chunked file was
		// read through its own seals, each chunk authenticated as it went,
		// and hashed as it passed (rescatter); a file still stored whole was
		// rebuilt by DecodeLegacyTo, which checks what it rebuilt against the
		// hash sealed inside the archive. Either way the hash is of the bytes
		// the parts actually hold, which is all Entry.Hash ever meant — so
		// the entry gets it, and the replica's hash is its hash from here on.
		current.Hash = fresh.Hash
	}
	if err := v.persistLocked(); err != nil {
		current.Replica = previous
		current.Hash = previousHash
		v.mu.Unlock()
		return replicaOutcome{warnings: discard()}, err
	}
	v.mu.Unlock()

	out.made = true
	if previous != nil {
		out.warnings = append(out.warnings, v.deleteReplicaShards(context.WithoutCancel(ctx), previous)...)
	}
	return out, nil
}

// deleteReplicaShards erases a replica's objects from the replica folders.
func (v *Vault) deleteReplicaShards(ctx context.Context, r *Replica) []string {
	if r == nil {
		return nil
	}
	return v.deleteStoredShardsAt(ctx, provider.Replicas, r.ArchiveID, r.ChunkCount, r.Shards)
}

// DropReplica erases one file's replica and forgets it, which is what
// "stop replicating" means when somebody wants the space back now rather than
// at the next sweep. The file's own parts are untouched.
//
// Forgotten first, erased second. The other order would, on an index that
// could not be written, put the record back on a replica whose objects had
// just gone — a replica the index says is there and a read finds is not.
// This way round the failure mode is objects the index no longer names,
// which is what the orphan scan is for.
func (v *Vault) DropReplica(ctx context.Context, id string) ([]string, error) {
	v.mu.Lock()
	if v.dataKey == nil {
		v.mu.Unlock()
		return nil, ErrLocked
	}
	entry := v.manifest.ByID(id)
	if entry == nil {
		v.mu.Unlock()
		return nil, fmt.Errorf("no such file: %s", id)
	}
	doomed := entry.Replica
	if doomed == nil {
		v.mu.Unlock()
		return nil, nil
	}
	entry.Replica = nil
	if err := v.persistLocked(); err != nil {
		entry.Replica = doomed
		v.mu.Unlock()
		return nil, err
	}
	v.mu.Unlock()

	return v.deleteReplicaShards(ctx, doomed), nil
}

// ---------------------------------------------------------------------------
// Replicas on a key the vault wants rid of

// replicaStaleKeyLocked reports whether a file's replica is sealed under a
// key other than the current one. The caller must hold at least the read
// lock.
func (v *Vault) replicaStaleKeyLocked(e *Entry) bool {
	return e.Replica != nil && e.Replica.KeyID != v.dataKeyID
}

// staleReplicasLocked counts the replicas still sealed under a key other than
// the current one, which is what keeps a retired key alive once every file
// has left it. The caller must hold at least the read lock.
func (v *Vault) staleReplicasLocked() int {
	n := 0
	for _, e := range v.manifest.Entries {
		if v.replicaStaleKeyLocked(e) {
			n++
		}
	}
	return n
}

// dropStaleReplicas forgets, and then erases, every replica sealed under a
// key other than the current one whose file is no longer on that key.
//
// A password change retires a key, and the worker re-makes replicas onto the
// new one — but only while the policy is active. Paused, cleared or merely
// metered, a replica stays on the retired key for as long as nobody makes
// it again, and with it stays the key: pruneRetiredKeysLocked keeps a key
// any replica names, so a whole-file copy readable with the old password
// outlives the change that was meant to end that. A replica is derived data,
// and the worker will make it again the moment the policy wants one, so the
// answer is to erase rather than re-encrypt.
//
// Only the replicas whose file has already moved. One whose file is still on
// the same retired key holds nothing that key does not already hold for the
// file, and it is the file's stand-in (ReadEither) for as long as the parts
// are on an account that may be down; it goes with the file, on the pass that
// moves the file.
//
// Forgotten in one write, erased after it: see DropReplica for why that
// order. The warnings are the erase's.
func (v *Vault) dropStaleReplicas(ctx context.Context) ([]string, error) {
	v.mu.Lock()
	if v.dataKey == nil {
		v.mu.Unlock()
		return nil, ErrLocked
	}
	var doomed []*Replica
	restore := map[*Entry]*Replica{}
	for _, e := range v.manifest.Entries {
		if !v.replicaStaleKeyLocked(e) || e.Replica.KeyID == e.KeyID {
			continue
		}
		restore[e] = e.Replica
		doomed = append(doomed, e.Replica)
		e.Replica = nil
	}
	if len(doomed) == 0 {
		v.mu.Unlock()
		return nil, nil
	}
	if err := v.persistLocked(); err != nil {
		for e, r := range restore {
			e.Replica = r
		}
		v.mu.Unlock()
		return nil, err
	}
	v.mu.Unlock()

	var warnings []string
	for _, r := range doomed {
		warnings = append(warnings, v.deleteReplicaShards(ctx, r)...)
	}
	return warnings, nil
}

// ---------------------------------------------------------------------------
// What the worker is doing

// ReplicationStatus is the policy and how far it has got, for a settings
// line and a progress panel.
type ReplicationStatus struct {
	Policy  *ReplicationPolicy `json:"policy,omitempty"`
	Folders map[string]string  `json:"folders,omitempty"`

	// Replicated counts the files with a replica of the policy's making that
	// can be read, Pending the ones wanting one — made yet or not — and Stale
	// the pending ones that have a replica, only an outdated one.
	// PendingBytes is what Pending weighs.
	//
	// Short is how many of the Replicated are missing a shard a cloud would
	// not take when they were made. They read back as they are, and are
	// topped up once the cloud takes writes again.
	Replicated   int   `json:"replicated"`
	Pending      int   `json:"pending"`
	Stale        int   `json:"stale"`
	PendingBytes int64 `json:"pending_bytes"`
	Short        int   `json:"short,omitempty"`

	// ReplicaBytes is what every replica occupies across the clouds.
	ReplicaBytes int64 `json:"replica_bytes"`

	// Active is the files being copied right now, the one taken up first
	// first. Current, CurrentDone and CurrentSize are that first one, for a
	// reader from when there was only ever one.
	Active      []ReplicaActive `json:"active,omitempty"`
	Current     string          `json:"current,omitempty"`
	CurrentDone int64           `json:"current_done,omitempty"`
	CurrentSize int64           `json:"current_size,omitempty"`
	Warnings    []string        `json:"warnings,omitempty"`
	LeftAlone   int             `json:"left_alone,omitempty"`

	// Resting is the replication clouds being left out for now because they
	// kept refusing writes. Replicas go on being made on the others.
	Resting []ReplicaRest `json:"resting,omitempty"`
	// ETA is how long the meter says what is pending will take, when it is
	// metered and something is pending.
	ETA        time.Duration `json:"-"`
	ETASeconds int64         `json:"eta_seconds,omitempty"`
}

// ReplicaActive is one file the worker has in hand.
type ReplicaActive struct {
	Path string `json:"path"`
	Done int64  `json:"done,omitempty"`
	Size int64  `json:"size,omitempty"`
	// TopUp says a missing shard is being put on, not a replica made.
	TopUp bool `json:"top_up,omitempty"`
}

// ReplicationStatus reports the policy and the worker's progress.
func (v *Vault) ReplicationStatus(now time.Time) (ReplicationStatus, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.dataKey == nil {
		return ReplicationStatus{}, ErrLocked
	}
	out := ReplicationStatus{Folders: map[string]string{}}
	for _, cfg := range v.providers {
		if cfg.ReplicaFolder != "" {
			out.Folders[cfg.ID] = cfg.ReplicaFolder
		}
	}
	p := v.manifest.Replication
	if p != nil {
		copied := *p
		copied.Accounts = append([]string(nil), p.Accounts...)
		out.Policy = &copied
	}
	v.replicateMu.Lock()
	defer v.replicateMu.Unlock()
	skip := v.replicate.skip
	out.Warnings = append([]string(nil), v.replicate.warnings...)
	out.Resting = v.replicate.rests.list(now)
	jobs := make([]*replicateJob, 0, len(v.replicate.active))
	for _, job := range v.replicate.active {
		jobs = append(jobs, job)
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].seq < jobs[j].seq })
	for _, job := range jobs {
		out.Active = append(out.Active, ReplicaActive{Path: job.path, Done: job.done, Size: job.of, TopUp: job.topUp})
	}
	if len(out.Active) > 0 {
		first := out.Active[0]
		out.Current, out.CurrentDone, out.CurrentSize = first.Path, first.Done, first.Size
	}

	targets := v.replicaTargetsLocked()
	for _, e := range v.manifest.Entries {
		if e.Replica != nil {
			for _, s := range e.Replica.Shards {
				out.ReplicaBytes += s.Size
			}
		}
		if !replicatedLocked(v.manifest, e) {
			continue
		}
		p := targets.of(e)
		if v.replicaCurrentLocked(e, p) {
			out.Replicated++
			continue
		}
		if until, ok := skip[e.ID]; ok && now.Before(until) {
			out.LeftAlone++
		}
		if v.replicaFitsLocked(e, p) {
			out.Replicated++
			out.Short++
			continue
		}
		out.Pending++
		out.PendingBytes += e.Size
		if e.Replica != nil {
			out.Stale++
		}
	}
	if p != nil && out.Pending > 0 && p.BytesPerDay > 0 {
		out.ETA = p.pacer().ETA(now, out.PendingBytes)
		out.ETASeconds = int64(out.ETA / time.Second)
	}
	return out, nil
}

// ReplicationKeepsBusy reports whether a replica is being made right now,
// which the server's idle timer should wait for.
func (v *Vault) ReplicationKeepsBusy() bool {
	v.replicateMu.Lock()
	defer v.replicateMu.Unlock()
	return len(v.replicate.active) > 0
}

// ReplicationSummary is the one line about replication a vault's Stats
// carry.
type ReplicationSummary struct {
	Accounts   int    `json:"accounts"`
	Scheme     string `json:"scheme"`
	Paused     bool   `json:"paused,omitempty"`
	Replicated int    `json:"replicated"`
	Pending    int    `json:"pending"`
	// Short is how many of the Replicated are a shard short for now.
	Short int `json:"short,omitempty"`
}

// replicationSummaryLocked is the summary for Stats. The caller must hold at
// least the read lock.
func (v *Vault) replicationSummaryLocked() *ReplicationSummary {
	p := v.manifest.Replication
	if p == nil {
		return nil
	}
	out := &ReplicationSummary{Accounts: len(p.Accounts), Scheme: p.Scheme().String(), Paused: p.Paused}
	if p.Scheme().IsWholeCopy() {
		out.Scheme = "whole"
	}
	targets := v.replicaTargetsLocked()
	for _, e := range v.manifest.Entries {
		if !replicatedLocked(v.manifest, e) {
			continue
		}
		p := targets.of(e)
		switch {
		case v.replicaCurrentLocked(e, p):
			out.Replicated++
		case v.replicaFitsLocked(e, p):
			out.Replicated++
			out.Short++
		default:
			out.Pending++
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Reading from a replica

// ReadSource says which placement a read is served from.
type ReadSource string

const (
	// ReadParts is the file's parts: every read until now.
	ReadParts ReadSource = "parts"
	// ReadReplica is the replica alone, and an error where there is none.
	ReadReplica ReadSource = "replica"
	// ReadEither is the parts, with the replica standing in for any chunk the
	// parts cannot give. Not a race: a chunk is fetched once, and the second
	// placement is asked only when the first has failed.
	ReadEither ReadSource = "either"
)

// ParseReadSource reads a source as a request names it. Empty is the parts.
func ParseReadSource(s string) (ReadSource, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(ReadParts):
		return ReadParts, nil
	case string(ReadReplica):
		return ReadReplica, nil
	case string(ReadEither):
		return ReadEither, nil
	}
	return "", fmt.Errorf("%q is not a place to read from: parts, replica or either", s)
}

// ErrNoReplica is returned when a read asks for a replica a file does not
// have.
var ErrNoReplica = errors.New("this file has no replica to read from")

// ErrReplicaShort is returned when a rebuild asks for a replica that records
// fewer shards than it takes to read it — one that lost accounts with the
// parts, and is no more a way back than they are.
var ErrReplicaShort = errors.New("this file's replica is short of the shards it takes to read it")

// ReadFrom chooses which placement a reader is served from.
func ReadFrom(source ReadSource) ReadOption {
	return func(r *ChunkedReader) { r.source = source }
}

// replicaView is the entry as if its replica were its placement: the same
// file, the same size and hash, with the archive ID, code, chunking, key and
// shards replaced by the replica's. It is what the read path is handed so
// that nothing in it has to know a replica from a part.
func (e *Entry) replicaView() *Entry {
	r := e.Replica
	if r == nil {
		return nil
	}
	view := *e
	view.ArchiveID = r.ArchiveID
	view.KeyID = r.KeyID
	view.Shards = append([]Shard(nil), r.Shards...)
	view.DataShards, view.TotalShards = r.DataShards, r.TotalShards
	view.ChunkSize, view.ChunkCount = r.ChunkSize, r.ChunkCount
	view.Replica = nil
	return &view
}

// hexHash is a whole-file hash the way the index writes it.
func hexHash(sum [32]byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 64)
	for i, b := range sum {
		out[i*2] = digits[b>>4]
		out[i*2+1] = digits[b&0x0f]
	}
	return string(out)
}
