package vault

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chinmay28/SandHarbor/internal/archive"
	"github.com/chinmay28/SandHarbor/internal/crypto"
	"github.com/chinmay28/SandHarbor/internal/provider"
)

// Putting the missing shards on a short replica.
//
// A replica made while one of its clouds was refusing is kept on the clouds
// that took it (replicateFile): k or more of its n shards, which is a replica
// that reads. This is the catching up. A code that rebuilds a chunk from any
// k of its shards rebuilds any one shard the same way (archive.RemakeShard),
// so the shard that never landed is cut again from k of the ones that did —
// read from the replica folders, not from the file's parts — and written to
// the cloud that owes it, under the replica's own archive ID:
//
//   - k objects come down and one goes up per chunk, where making the replica
//     again would be the whole file down, all n shards up, and the old ones
//     erased;
//   - nothing the replica already has is touched, so it reads the whole time
//     and can only come out of this with more shards than it went in with;
//   - the index is written once, at the end, with a replica that is the old
//     one plus the shards that landed (a replica is never changed in place:
//     see Entry.Replica).
//
// A shard is all of its chunks or it is not recorded, which is the rule an
// upload keeps: one that fails part-way has the objects it wrote erased, and
// the cloud is told on (accountRests), so a cloud that is still down is found
// out by the first file and not by every one behind it.

// topUpReplica writes the shards one file's replica is missing to the policy
// accounts that owe them and are not being rested, and records the ones that
// landed.
//
// made is false with no error when there was nothing to do: the file or its
// replica is gone, was made again meanwhile, is not short after all, or every
// cloud it is waiting on is resting. An error means no shard landed; with
// several missing, the ones that did land are recorded and the rest are
// warnings, and short says the replica is still not whole.
func (v *Vault) topUpReplica(ctx context.Context, id string, at func() time.Time, progress func(done, size int64)) (replicaOutcome, error) {
	resting := v.restingReplicaAccounts(at())

	v.mu.RLock()
	if v.dataKey == nil {
		v.mu.RUnlock()
		return replicaOutcome{}, ErrLocked
	}
	entry := v.manifest.ByID(id)
	var policy *ReplicationPolicy
	if entry != nil {
		policy = v.replicaTargetsLocked().of(entry)
	}
	if entry == nil || !policy.Active() || !v.replicaFitsLocked(entry, policy) {
		v.mu.RUnlock()
		return replicaOutcome{}, nil
	}
	view := entry.replicaView()
	gaps := awakeGaps(replicaGaps(entry.Replica, policy.Accounts), resting)
	targets := make(map[string]provider.Config, len(gaps))
	for _, g := range gaps {
		cfg, ok := v.configForLocked(g.accountID)
		if !ok {
			continue
		}
		if root, err := replicaConfig(cfg); err == nil {
			targets[g.accountID] = root
		}
	}
	v.mu.RUnlock()

	if len(gaps) == 0 {
		return replicaOutcome{}, nil
	}
	if !view.Chunked() {
		return replicaOutcome{}, errors.New("the replica is a shard short and is not in the chunked format, so the shard cannot be cut again")
	}

	snap, err := v.snapshotRead(view, provider.Replicas)
	if err != nil {
		return replicaOutcome{}, err
	}
	defer crypto.ZeroBytes(snap.dataKey)

	// The shards the missing ones are cut from: the replica's own, on
	// accounts this machine can reach.
	sources := *view
	sources.Shards = sources.Shards[:0:0]
	for _, s := range view.Shards {
		if cfg, ok := snap.configs[s.ProviderID]; ok && !v.livesElsewhere(cfg) {
			sources.Shards = append(sources.Shards, s)
		}
	}

	// Spoken for while it is being added to: a sweep of the replica folders
	// that ran now would find objects the index does not record yet.
	defer v.flights.hold(view.ArchiveID)()

	var out replicaOutcome
	var added []Shard
	var first error
	total := int64(view.ChunkCount) * int64(len(gaps))
	var done atomic.Int64
	for _, g := range gaps {
		cfg, ok := targets[g.accountID]
		if !ok {
			err = fmt.Errorf("shard %d: the account that owes it has no replica folder to write to", g.part)
		} else {
			var shard Shard
			shard, err = v.remakeReplicaShard(ctx, &sources, snap, g.part, cfg, func() {
				if progress != nil {
					progress(done.Add(1)*view.Size/total, view.Size)
				}
			})
			if err == nil {
				added = append(added, shard)
				v.noteReplicaWrites(at(), []Shard{shard}, nil)
				continue
			}
			var refused *shardRefused
			if errors.As(err, &refused) {
				v.noteReplicaWrites(at(), nil, []ShardFailure{{
					Part: g.part, AccountID: g.accountID, Account: cfg.Name, Kind: string(cfg.Kind), Reason: refused.err.Error(),
				}})
			}
		}
		if errors.Is(err, ErrLocked) || ctx.Err() != nil {
			first = err
			break
		}
		out.warnings = append(out.warnings, err.Error())
		if first == nil {
			first = err
		}
	}

	erase := func() {
		out.warnings = append(out.warnings,
			v.deleteStoredShardsAt(context.WithoutCancel(ctx), provider.Replicas, view.ArchiveID, view.ChunkCount, added)...)
	}
	if len(added) == 0 {
		return replicaOutcome{}, first
	}
	if err := ctx.Err(); err != nil {
		erase()
		return replicaOutcome{warnings: out.warnings}, err
	}

	v.mu.Lock()
	if v.dataKey == nil {
		// Locked, not changed: the index cannot be read to know whether the
		// replica is still this one, and what was written is where it
		// belongs. The stray scan records a shard found like this.
		v.mu.Unlock()
		return replicaOutcome{warnings: out.warnings}, ErrLocked
	}
	current := v.manifest.ByID(id)
	if current == nil || current.Replica == nil || current.Replica.ArchiveID != view.ArchiveID {
		// Deleted, dropped or made again while the shard was being cut. What
		// was written belongs to a replica nothing points at any more.
		v.mu.Unlock()
		erase()
		return replicaOutcome{warnings: out.warnings}, nil
	}
	previous := current.Replica
	fresh := *previous
	fresh.Shards = append([]Shard(nil), previous.Shards...)
	held, on := map[int]bool{}, map[string]bool{}
	for _, s := range previous.Shards {
		held[s.Part], on[s.ProviderID] = true, true
	}
	for _, s := range added {
		// Recorded meanwhile — a reattach found the same objects, or the
		// shard's place was taken — and then there is nothing to add.
		if held[s.Part] || on[s.ProviderID] {
			continue
		}
		fresh.Shards = append(fresh.Shards, s)
	}
	sortShards(fresh.Shards)
	current.Replica = &fresh
	if err := v.persistLocked(); err != nil {
		current.Replica = previous
		v.mu.Unlock()
		erase()
		return replicaOutcome{warnings: out.warnings}, err
	}
	v.mu.Unlock()

	out.made = true
	out.short = fresh.Redundancy() < fresh.TotalShards
	return out, nil
}

// shardRefused marks an error as the target account turning a write away, as
// opposed to the sources not giving up what the shard is cut from.
type shardRefused struct {
	err error
}

func (e *shardRefused) Error() string { return e.err.Error() }
func (e *shardRefused) Unwrap() error { return e.err }

// remakeReplicaShard cuts one shard of a replica again, chunk by chunk, from
// the shards in sources, and writes it to target — the account at its
// replica folder. It returns the shard's record, under the account's real
// ID, once every chunk of it is there.
//
// All or nothing: on any failure the objects it wrote are erased and the
// error says which side failed (shardRefused for the target). onChunk is
// called once per chunk written, from the goroutines writing them.
func (v *Vault) remakeReplicaShard(ctx context.Context, sources *Entry, snap *readSnapshot, part int, target provider.Config, onChunk func()) (Shard, error) {
	p, err := v.buildProvider(target)
	if err != nil {
		return Shard{}, &shardRefused{fmt.Errorf("shard %d → %s: %w", part, target.Name, err)}
	}

	var mu sync.Mutex
	var first error
	var size int64
	var wrote []string
	fail := func(err error) {
		mu.Lock()
		if first == nil {
			first = err
		}
		mu.Unlock()
	}
	failed := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return first != nil
	}

	// A handful at a time, as a lost part is put back: each in flight holds
	// k shards of one chunk and the chunk itself.
	window := make(chan struct{}, min(max(v.Tuning().TransferWindow, 1), 4))
	var wg sync.WaitGroup
	for index := 0; index < sources.ChunkCount; index++ {
		if failed() || ctx.Err() != nil {
			break
		}
		window <- struct{}{}
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			defer func() { <-window }()
			if failed() {
				return
			}
			shards, err := v.gatherChunkShards(ctx, sources, index, snap.configs, snap.dataKey, nil)
			if err != nil {
				fail(fmt.Errorf("shard %d: reading chunk %d of the replica: %w", part, index+1, err))
				return
			}
			blob, err := archive.RemakeShard(shards, part, snap.dataKey)
			if err != nil {
				fail(fmt.Errorf("shard %d: cutting chunk %d again: %w", part, index+1, err))
				return
			}
			key := ChunkShardKey(sources.ArchiveID, index, part)
			// Not a fresh put: an earlier top-up that was cut off, or a
			// record a disconnect dropped, may have left this object here.
			if err := v.meteredPut(ctx, p, target, key, blob); err != nil {
				fail(&shardRefused{fmt.Errorf("shard %d → %s: %w", part, target.Name, err)})
				return
			}
			mu.Lock()
			size += int64(len(blob))
			wrote = append(wrote, key)
			mu.Unlock()
			onChunk()
		}(index)
	}
	wg.Wait()

	if first == nil {
		first = ctx.Err()
	}
	if first != nil {
		for _, key := range wrote {
			_ = p.Delete(context.WithoutCancel(ctx), key)
		}
		return Shard{}, first
	}
	return Shard{
		Part:         part,
		ProviderID:   accountIDOf(target.ID),
		ProviderName: target.Name,
		ProviderKind: string(target.Kind),
		Key:          ChunkShardKey(sources.ArchiveID, 0, part),
		Size:         size,
	}, nil
}
