package vault

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/chinmay28/SandHarbor/internal/archive"
	"github.com/chinmay28/SandHarbor/internal/crypto"
	"github.com/google/uuid"
)

// UploadStream stores a file read from r, scattering it a chunk at a time so
// that memory is bounded by the chunk window rather than by the file. It is
// what a large upload arriving over the network wants, where Upload would need
// the whole thing in RAM first.
//
// The stream is spooled to a temporary file beside the vault before anything is
// sent, and the reason is the whole-file SHA-256: every chunk carries it (§7.1),
// so it has to be known before the first chunk can be sealed, and a stream only
// yields it after the last byte. Spooling trades the memory Upload would have
// used for disk, which is the point — a 40 GB film is storable either way, but
// only one of them fits.
//
// The spool holds plaintext, briefly. It lives in the vault's own directory
// rather than the system temp dir, so it inherits whatever protects the vault
// file, and it is removed on every path out including failure.
func (v *Vault) UploadStream(ctx context.Context, scope Scope, dir, name string, r io.Reader, opts UploadOptions) (*Entry, []string, error) {
	staged, err := v.stageUpload(scope, dir, name, r)
	if err != nil {
		return nil, nil, err
	}
	return staged.store(ctx, opts)
}

// stagedUpload is the first half of UploadStream, done: a file read off its
// stream and onto this machine's disk, checked for where it is going, its
// length and its hash known — and nothing of it sent anywhere yet.
//
// The two halves are apart for the caller whose stream can only be read in
// order and only now, and who has more files behind this one: an archive
// being unpacked. Reading an entry to the spool is quick and has to be done
// in the archive's order; storing it is the slow half, and is the one that
// can be done for several files at once (see Extract).
//
// A staged upload holds a spool, so exactly one of store and discard must be
// called on it, on every path.
type stagedUpload struct {
	v     *Vault
	scope Scope
	dir   string
	name  string
	spool *os.File
	size  int64
	hash  [32]byte
}

// stageUpload checks where a file is going and reads it to a spool.
func (v *Vault) stageUpload(scope Scope, dir, name string, r io.Reader) (*stagedUpload, error) {
	name, err := SanitizeName(name)
	if err != nil {
		return nil, failedAt(UploadPlacing, err)
	}

	dir, err = v.destinationLocked(scope, dir)
	if err != nil {
		return nil, failedAt(UploadPlacing, err)
	}

	spool, size, hash, err := v.spool(r)
	if err != nil {
		return nil, failedAt(UploadReading, err)
	}
	return &stagedUpload{v: v, scope: scope, dir: dir, name: name, spool: spool, size: size, hash: hash}, nil
}

// discard gives up a staged upload that is not going to be stored.
func (s *stagedUpload) discard() { s.v.discardSpool(s.spool) }

// store scatters the staged file and records it, which is the second half of
// UploadStream, and removes the spool whatever comes of it.
func (s *stagedUpload) store(ctx context.Context, opts UploadOptions) (*Entry, []string, error) {
	v := s.v
	defer s.discard()

	// Asked before anything leaves for a cloud: a file its folder's quota
	// has no room for is refused here, not scattered and then taken back.
	if err := v.admitUpload(s.scope, s.dir, s.name, s.size, opts.Overwrite); err != nil {
		return nil, nil, failedAt(UploadPlacing, err)
	}
	placed, err := v.scatterStream(ctx, s.scope, s.name, s.spool, s.size, s.hash,
		spread{dir: s.dir, preferred: opts.Accounts, exact: true, scheme: opts.Scheme}, v.uploadChunkSize(),
		opts.OnScattered)
	defer v.releaseDataKey(placed.keyID)
	if err != nil {
		return nil, placed.warnings, err
	}

	// DetectMIME sniffs the head of the file, which is one chunk's worth at
	// most and already on local disk.
	head := make([]byte, 512)
	n, _ := s.spool.ReadAt(head, 0)

	return v.commitUpload(ctx, s.scope, s.dir, s.name, s.size, DetectMIME(s.name, head[:n]), placed, opts)
}

// UploadStreamAt stores a file the caller can already read at an offset,
// skipping the spool UploadStream would make.
//
// It exists for the HTTP upload handler. Go's multipart parser has already
// written anything large to a temporary file, so spooling it a second time
// would put a 4 GB film on disk twice — which on a Raspberry Pi's SD card is
// both slow and the difference between fitting and not. Everything else is
// identical: the whole-file hash still has to be known before the first chunk
// is sealed, so src is read once to compute it and then rewound.
func (v *Vault) UploadStreamAt(ctx context.Context, scope Scope, dir, name string, src io.ReadSeeker, size int64, opts UploadOptions) (*Entry, []string, error) {
	name, err := SanitizeName(name)
	if err != nil {
		return nil, nil, failedAt(UploadPlacing, err)
	}

	dir, err = v.destinationLocked(scope, dir)
	if err != nil {
		return nil, nil, failedAt(UploadPlacing, err)
	}

	if err := v.admitUpload(scope, dir, name, size, opts.Overwrite); err != nil {
		return nil, nil, failedAt(UploadPlacing, err)
	}

	readerAt, ok := src.(io.ReaderAt)
	if !ok {
		// Nothing to gain over the spooling path, and correctness beats the
		// optimisation: fall back rather than guess.
		if _, err := src.Seek(0, io.SeekStart); err != nil {
			return nil, nil, failedAt(UploadReading, fmt.Errorf("rewinding the upload: %w", err))
		}
		return v.UploadStream(ctx, scope, dir, name, src, opts)
	}

	digest := sha256.New()
	if _, err := io.Copy(digest, src); err != nil {
		return nil, nil, failedAt(UploadReading, fmt.Errorf("reading the upload: %w", err))
	}
	var hash [32]byte
	copy(hash[:], digest.Sum(nil))

	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, nil, failedAt(UploadReading, fmt.Errorf("rewinding the upload: %w", err))
	}

	placed, err := v.scatterStream(ctx, scope, name, readerAt, size, hash,
		spread{dir: dir, preferred: opts.Accounts, exact: true, scheme: opts.Scheme}, v.uploadChunkSize(),
		opts.OnScattered)
	defer v.releaseDataKey(placed.keyID)
	if err != nil {
		return nil, placed.warnings, err
	}

	head := make([]byte, 512)
	n, _ := readerAt.ReadAt(head, 0)

	return v.commitUpload(ctx, scope, dir, name, size, DetectMIME(name, head[:n]), placed, opts)
}

// NewSpool makes an empty temporary file beside the vault for a caller that
// has to write a file before it can store it — something another program
// produces, such as a film remuxed out of a disc image — and returns it with
// the function that removes it. Store it with UploadStreamAt, which reads it
// in place rather than copying it into a spool of its own.
//
// It is the same file an upload spools into, in the same place and for the
// same reasons: plaintext, kept under whatever protects the vault file,
// readable by its owner alone, and held against the housekeeping scan for as
// long as it is in use. discard must be called on every path out.
func (v *Vault) NewSpool() (f *os.File, discard func(), err error) {
	f, err = os.CreateTemp(filepath.Dir(v.path), ".sand-upload-*")
	if err != nil {
		return nil, nil, fmt.Errorf("creating a temporary file: %w", err)
	}
	v.holdSpool(f.Name())
	if err := f.Chmod(0600); err != nil {
		v.discardSpool(f)
		return nil, nil, fmt.Errorf("securing the temporary file: %w", err)
	}
	return f, func() { v.discardSpool(f) }, nil
}

// spool copies a stream to a temporary file, returning it rewound along with
// the length and hash of what went through.
func (v *Vault) spool(r io.Reader) (*os.File, int64, [32]byte, error) {
	var hash [32]byte

	f, err := os.CreateTemp(filepath.Dir(v.path), ".sand-upload-*")
	if err != nil {
		return nil, 0, hash, fmt.Errorf("creating a temporary file for the upload: %w", err)
	}
	// Held from the moment it exists, so that the housekeeping scan in
	// leftovers.go — which cannot tell a spool being filled from one a killed
	// process abandoned — never offers this one for deletion while it is
	// growing. Released by discardSpool, on every path out of the upload.
	v.holdSpool(f.Name())

	if err := f.Chmod(0600); err != nil {
		v.discardSpool(f)
		return nil, 0, hash, fmt.Errorf("securing the temporary upload file: %w", err)
	}

	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, digest), r)
	if err != nil {
		v.discardSpool(f)
		return nil, 0, hash, fmt.Errorf("reading the upload: %w", err)
	}
	if err := f.Sync(); err != nil {
		v.discardSpool(f)
		return nil, 0, hash, fmt.Errorf("writing the upload to disk: %w", err)
	}

	copy(hash[:], digest.Sum(nil))
	return f, size, hash, nil
}

// scatterStream is scatterChunked reading from a file rather than a slice. The
// two differ only in where a chunk's plaintext comes from; everything about
// placement, per-part all-or-nothing and rollback is the same.
//
// onScattered may be nil, and is the only way anything watching a long upload
// learns it is moving. See UploadOptions.OnScattered for what it counts.
func (v *Vault) scatterStream(ctx context.Context, scope Scope, name string, src io.ReaderAt, size int64, hash [32]byte, sp spread, chunkSize uint32, onScattered func(done, size int64)) (placement, error) {
	// Timed from here to the last shard written, for the speed figures:
	// what storing a file of this kind costs end to end. See throughput.go.
	started := time.Now()
	target, err := v.snapshotTarget(scope, sp)
	if err != nil {
		return placement{}, failedAt(UploadPlacing, err)
	}
	defer crypto.ZeroBytes(target.dataKey)

	out := placement{keyID: target.keyID, originalHash: hash}

	var archiveID [16]byte
	u := uuid.New()
	copy(archiveID[:], u[:])
	out.archiveID = hex.EncodeToString(archiveID[:])

	// Held for the same reason scatterChunked holds its ID: nothing written
	// from here is the index's yet, and a sweep must not be the one to decide
	// what that means. See inflight.go.
	defer v.flights.hold(out.archiveID)()

	seed := binary.BigEndian.Uint64(archiveID[:8])
	plan, scheme, err := target.planFor(seed)
	if err != nil {
		return out, failedAt(UploadPlacing, err)
	}
	out.scheme = scheme

	chunks, err := archive.PlanChunks(archiveID, name, hash, uint64(size), chunkSize, scheme)
	if err != nil {
		return out, failedAt(UploadPlacing, err)
	}
	out.chunkSize = int64(chunks.ChunkSize)
	out.chunkCount = int(chunks.ChunkCount)

	next := uint32(0)
	written, failures, err := v.putChunks(ctx, target, plan, chunks, func() ([]byte, error) {
		want, err := chunks.PlaintextSize(next)
		if err != nil {
			return nil, err
		}
		// A fresh buffer per chunk: the goroutine encoding the previous one is
		// still reading from its own.
		buf := make([]byte, want)
		if _, err := io.ReadFull(io.NewSectionReader(src, int64(next)*int64(chunks.ChunkSize), int64(want)), buf); err != nil {
			// Marked here, where it is known to be the spool and not a
			// cloud: putChunks wraps it with the chunk and hands it back,
			// and the stage survives the wrapping.
			return nil, failedAt(UploadReading, fmt.Errorf("reading chunk %d back from the spool: %w", next, err))
		}
		next++
		if onScattered != nil {
			onScattered(min(int64(next)*int64(chunks.ChunkSize), size), size)
		}
		return buf, nil
	})
	if err != nil {
		v.eraseChunks(context.WithoutCancel(ctx), target, plan, out.archiveID, chunks.ChunkCount)
		return out, failedAt(UploadScattering, err)
	}

	for shard, failure := range failures {
		out.warnings = append(out.warnings, failure.String())
		out.failures = append(out.failures, failure)
		if failure.Skipped {
			continue
		}
		v.eraseShardChunks(context.WithoutCancel(ctx), target, plan, out.archiveID, shard, chunks.ChunkCount)
	}

	out.shards = written
	sortShards(out.shards)

	if distinctShards(out.shards) < scheme.Data {
		v.eraseChunks(context.WithoutCancel(ctx), target, plan, out.archiveID, chunks.ChunkCount)
		err := shortOfShards(distinctShards(out.shards), scheme.Data, scheme.Total, failures)
		out.shards = nil
		return out, err
	}

	v.reads.loaded(kindOfName(name), loadStore, size, time.Since(started))
	return out, nil
}

// commitUpload records a scattered file in the index, which is the half of an
// upload that both Upload and UploadStream do identically once the bytes are on
// the accounts.
//
// The caller keeps the placement's key held until this returns — see
// holdDataKeyLocked — so that the generation the parts were sealed under is
// still here to be named. It is checked all the same, because a recovery or
// a kit import replaces the keys outright and no hold survives that.
func (v *Vault) commitUpload(ctx context.Context, scope Scope, dir, name string, size int64, mime string, placed placement, opts UploadOptions) (*Entry, []string, error) {
	shards, warnings := placed.shards, placed.warnings

	// Two different questions, and only one of them is about now. CreatedAt is
	// when the file entered this vault; ModifiedAt is the file's own age, which
	// the upload keeps when it was given one — see UploadOptions.ModifiedAt.
	now := time.Now().UTC()
	modified := now
	if !opts.ModifiedAt.IsZero() {
		modified = opts.ModifiedAt.UTC()
	}
	entry := &Entry{
		ID:          uuid.NewString(),
		Dir:         dir,
		Name:        name,
		Size:        size,
		Hash:        hex.EncodeToString(placed.originalHash[:]),
		MIME:        mime,
		ArchiveID:   placed.archiveID,
		KeyID:       placed.keyID,
		CreatedAt:   now,
		ModifiedAt:  modified,
		Shards:      shards,
		ChunkSize:   placed.chunkSize,
		ChunkCount:  placed.chunkCount,
		DataShards:  placed.scheme.Data,
		TotalShards: placed.scheme.Total,
	}

	v.mu.Lock()
	m, err := v.manifestForLocked(scope)
	if err == nil {
		err = v.placedKeyHeldLocked(placed.keyID)
	}
	if err != nil {
		v.mu.Unlock()
		v.deleteEntryShards(context.WithoutCancel(ctx), entry)
		return nil, warnings, failedAt(UploadRecording, err)
	}

	// The quota, asked where the answer counts: under the lock the row is
	// added under, so two uploads cannot both take the last of the room.
	if scope.Main() {
		if err := admitUploadLocked(m, dir, name, size, opts.Overwrite); err != nil {
			v.mu.Unlock()
			v.deleteEntryShards(context.WithoutCancel(ctx), entry)
			return nil, warnings, failedAt(UploadRecording, err)
		}
	}

	var replaced *Entry
	if existing := m.ByPath(JoinPath(dir, name)); existing != nil {
		if opts.Overwrite {
			replaced = existing
			m.remove(existing.ID)
			// Everything the replaced row carried goes in the same write,
			// as Delete does: a film title, a repo, a folder's chosen
			// picture, each keyed by an ID nothing names any more.
			m.forgetMovies(existing.ID)
			m.forgetRepos(existing.ID)
			m.forgetFolderArt(existing.ID)
		} else {
			entry.Name = m.uniqueName(dir, name)
		}
	}

	m.add(entry)
	// The row can wait for its write where the vault writes its index behind
	// its uploads: the parts are down, and a row lost with the machine is a
	// file to send again. See indexbehind.go.
	deferred, err := v.persistSoonLocked()
	if err != nil {
		m.remove(entry.ID)
		if replaced != nil {
			m.add(replaced)
		}
	}

	// The replaced version's parts are unreferenced once the index on disk
	// stops naming them, and not a moment before: until then they are the
	// only copy of the file the disk says is there. Best effort either way,
	// so a failure here does not fail the upload.
	var erase func()
	if err == nil && replaced != nil {
		cleanup := context.WithoutCancel(ctx)
		erase = func() {
			v.deleteEntryShards(cleanup, replaced)
			v.deleteReplicaShards(cleanup, replaced.Replica)
			// Its thumbnail showed the old contents and is keyed by an ID
			// nothing points at any more.
			v.removeThumbs(cleanup, scope, dir, replaced.ID)
		}
		if deferred {
			v.afterIndexWriteLocked(erase)
			erase = nil
		}
	}
	v.mu.Unlock()

	if err != nil {
		v.deleteEntryShards(context.WithoutCancel(ctx), entry)
		return nil, warnings, failedAt(UploadRecording, err)
	}
	if erase != nil {
		erase()
	}

	if stored := distinctShards(shards); stored < placed.scheme.Total {
		spare := stored - placed.scheme.Data
		warnings = append(warnings, fmt.Sprintf(
			"stored %d of the %d shards %s calls for — the file is recoverable, but only %d more "+
				"account(s) can go dark before it is not",
			stored, placed.scheme.Total, placed.scheme, spare))
	}

	// Said once the file is safely down rather than before a byte of it moves:
	// a quota is a line somebody drew through their own storage, not a reason
	// to store a file on fewer clouds than it was cut for. See quotaWarnings.
	warnings = append(warnings, v.quotaWarnings(shardBytesByProvider(shards))...)

	return entry, warnings, nil
}
