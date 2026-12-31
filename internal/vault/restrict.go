package vault

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"sync"
	"time"

	"github.com/chinmay28/SandHarbor/internal/crypto"
)

// Restricted files.
//
// A restricted file is listed like any other — its name, size, dates and type
// are all there in the browser, the search, the share — but its contents are
// not served: no download, stream, preview, thumbnail, zip, snapshot or export
// of it, from any surface, until restricted files are opened with a password
// of their own. They then stay open while they are being used, and close by
// themselves once nothing has asked for one for a while, when the vault
// locks, or when somebody closes them.
//
// That is the difference from a sub vault, which hides a file's existence as
// well as its contents and has to be assigned to as a separate tree. Marking
// is an index write and nothing more: a file or folder is restricted in
// place, and unmarked in place.
//
// What enforces it. The password here is a lock on what this program will
// serve, not a key the file's parts are sealed under: they stay sealed under
// the vault's data key like every other file. So it holds against everybody
// who reaches the vault through SAND — the browser, WebDAV, a TV, the CLI, an
// unlocked laptop left open — and not against somebody holding the main
// password, the vault file and the will to write their own reader. What has to
// be unreadable to the main password belongs in a sub vault.
//
// The pieces:
//
//   - Entry.Restricted and Manifest.RestrictedFolders say what is restricted.
//     A file is restricted when it is marked or sits under a marked folder,
//     and a file under a marked folder is marked as well on the next index
//     write (inheritRestriction), so that moving it out does not free it.
//   - Manifest.Restriction verifies the password. It is in the index, sealed
//     with it, so it travels with the backup and between machines.
//   - restrictGate, on the Vault, is whether restricted files are open and
//     until when. It is per process and never written down.
//   - RestrictedGrant (grant.go) is the same leave given to one holder — one
//     signed-in session of some front end — rather than to everybody at the
//     vault: its reads pass while the vault's own gate stays shut.
//   - Every content read that leaves the program asks the gate (admitLocked);
//     the work the vault does on its own files — re-encryption, checks,
//     checksums — reads through internalRead and is not asked.

// ErrRestricted is returned for a read of a restricted file while restricted
// files are closed.
var ErrRestricted = errors.New("this is a restricted file: open restricted files to read it")

// ErrNoRestrictionPassword is returned when something is to be restricted, or
// restricted files opened, before a password for them has been set.
var ErrNoRestrictionPassword = errors.New("no password has been set for restricted files")

// ErrRestrictedByFolder is returned for unmarking something that would stay
// restricted anyway, because a folder above it is. Wrapped with the folder.
var ErrRestrictedByFolder = errors.New("restricted by the folder it is in")

// ErrRestrictionsRemain is returned for removing the password while files or
// folders are still marked: they would be restricted with no way to open them.
var ErrRestrictionsRemain = errors.New("files or folders are still restricted")

// DefaultRestrictedIdle is how long restricted files stay open with nothing
// read from them, when opening does not say.
const DefaultRestrictedIdle = 15 * time.Minute

// MaxRestrictedIdle is the longest they may be asked to stay open unused.
const MaxRestrictedIdle = 24 * time.Hour

// minRestrictionPassword is the shortest password accepted. The password is
// stretched with the vault's own Argon2id, but a short one is still a short
// one, and this one guards against people sitting at an unlocked vault.
const minRestrictionPassword = 4

// restrictionCheckPlaintext is sealed under the restriction password's key;
// opening it is what verifies the password.
const restrictionCheckPlaintext = "SAND-RESTRICTED-OK"

// ---------------------------------------------------------------------------
// The password
// ---------------------------------------------------------------------------

// RestrictionLock verifies the restricted-files password: the Argon2id
// parameters and salt it is stretched with, and a constant sealed under the
// result. Nothing else is sealed under it.
type RestrictionLock struct {
	KDF   kdfParams `json:"kdf"`
	Check sealed    `json:"check"`

	// SetAt is when the password was last set, which decides between two
	// machines that each changed it. See merge.go.
	SetAt time.Time `json:"set_at"`
}

// newRestrictionLock makes the verifier for a password.
func newRestrictionLock(password string, now time.Time) (*RestrictionLock, error) {
	if len(password) < minRestrictionPassword {
		return nil, fmt.Errorf("the password for restricted files must be at least %d characters", minRestrictionPassword)
	}
	params := crypto.DefaultArgon2Params()
	salt, err := crypto.GenerateSalt(params.SaltLen)
	if err != nil {
		return nil, err
	}
	key := crypto.DeriveKey(password, salt, params)
	defer crypto.ZeroBytes(key)
	check, err := seal(key, []byte(restrictionCheckPlaintext))
	if err != nil {
		return nil, err
	}
	return &RestrictionLock{
		KDF: kdfParams{
			Salt:    base64.StdEncoding.EncodeToString(salt),
			Time:    params.Time,
			Memory:  params.Memory,
			Threads: params.Threads,
		},
		Check: check,
		SetAt: now.UTC(),
	}, nil
}

// verify reports whether password is the one the lock was made for, as
// ErrWrongPassword when it is not.
func (l *RestrictionLock) verify(password string) error {
	params, salt, err := l.KDF.toArgon2()
	if err != nil {
		return err
	}
	key := crypto.DeriveKey(password, salt, params)
	defer crypto.ZeroBytes(key)
	plain, err := open(key, l.Check)
	if err != nil || subtle.ConstantTimeCompare(plain, []byte(restrictionCheckPlaintext)) != 1 {
		return ErrWrongPassword
	}
	return nil
}

// laterLock is whichever of two verifiers was set last, for a merge.
func laterLock(local, remote *RestrictionLock) *RestrictionLock {
	switch {
	case local == nil:
		return remote
	case remote == nil:
		return local
	case remote.SetAt.After(local.SetAt):
		return remote
	default:
		return local
	}
}

// ---------------------------------------------------------------------------
// The gate
// ---------------------------------------------------------------------------

// restrictGate is whether restricted files are open, and until when. The zero
// value is closed. Opening sets an idle period; every admitted read moves the
// deadline that far on, so a film being watched does not close under its
// viewer, and a vault walked away from closes on its own.
type restrictGate struct {
	mu    sync.Mutex
	until time.Time
	idle  time.Duration

	// now is the clock, for tests; nil is time.Now.
	now func() time.Time
}

func (g *restrictGate) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

// open opens the gate for idle, and returns when it will close unless used.
func (g *restrictGate) open(idle time.Duration) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.idle = idle
	g.until = g.clock().Add(idle)
	return g.until
}

// close shuts the gate.
func (g *restrictGate) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.until, g.idle = time.Time{}, 0
}

// admit reports whether the gate is open, and if it is, counts the asking as
// use and moves the deadline on.
func (g *restrictGate) admit() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock()
	if g.until.IsZero() || !now.Before(g.until) {
		g.until, g.idle = time.Time{}, 0
		return false
	}
	g.until = now.Add(g.idle)
	return true
}

// state reports whether the gate is open, until when and for how long each
// use keeps it so, without counting the asking as use.
func (g *restrictGate) state() (open bool, until time.Time, idle time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.until.IsZero() || !g.clock().Before(g.until) {
		return false, time.Time{}, 0
	}
	return true, g.until, g.idle
}

// isOpen is state's first answer.
func (g *restrictGate) isOpen() bool {
	open, _, _ := g.state()
	return open
}

// ---------------------------------------------------------------------------
// What is restricted
// ---------------------------------------------------------------------------

// restrictingFolder returns the marked folder that restricts dir — dir itself
// or the nearest folder above it — if there is one.
func (m *Manifest) restrictingFolder(dir string) (string, bool) {
	if len(m.RestrictedFolders) == 0 {
		return "", false
	}
	for d := CleanDir(dir); ; d = CleanDir(path.Dir(d)) {
		if m.RestrictedFolders[d] {
			return d, true
		}
		if d == "/" {
			return "", false
		}
	}
}

// restricted reports whether a file's contents are restricted: it is marked,
// or a folder it is in is.
func (m *Manifest) restricted(e *Entry) bool {
	if e.Restricted {
		return true
	}
	_, under := m.restrictingFolder(e.Dir)
	return under
}

// inheritRestriction marks every file under a restricted folder that is not
// marked yet, and reports how many it marked. A file moved into a restricted
// folder is restricted by being there; this is what keeps it restricted once
// it is moved out again.
func (m *Manifest) inheritRestriction() int {
	if len(m.RestrictedFolders) == 0 {
		return 0
	}
	marked := 0
	for _, e := range m.Entries {
		if e.Restricted {
			continue
		}
		if _, under := m.restrictingFolder(e.Dir); under {
			e.Restricted = true
			marked++
		}
	}
	return marked
}

// hasRestrictions reports whether anything in this index is marked.
func (m *Manifest) hasRestrictions() bool {
	if len(m.RestrictedFolders) > 0 {
		return true
	}
	for _, e := range m.Entries {
		if e.Restricted {
			return true
		}
	}
	return false
}

// dropRestrictedFolders forgets the marks on a folder and everything under
// it, for a folder that is going. The files under it go with it, or have
// already been marked themselves.
func (m *Manifest) dropRestrictedFolders(dir string) {
	if len(m.RestrictedFolders) == 0 {
		return
	}
	dir = CleanDir(dir)
	for stored := range m.RestrictedFolders {
		if underDir(stored, dir) {
			delete(m.RestrictedFolders, stored)
		}
	}
	if len(m.RestrictedFolders) == 0 {
		m.RestrictedFolders = nil
	}
}

// moveRestrictedFolders rewrites the marks for a folder moved from oldDir to
// newDir, and returns a function that puts them back. A folder that was
// restricted by a folder above it — and so is leaving its restriction behind
// — is marked itself at its new place: moving a folder must never be how
// something stops being restricted.
func (m *Manifest) moveRestrictedFolders(oldDir, newDir string) func() {
	previous := m.RestrictedFolders
	_, wasRestricted := m.restrictingFolder(oldDir)
	if len(m.RestrictedFolders) == 0 && !wasRestricted {
		return func() {}
	}
	// Every file going is marked before it goes, so that a file restricted
	// only by a folder it is leaving does not leave unrestricted.
	inherited := m.markUnder(oldDir)

	rekeyed := make(map[string]bool, len(m.RestrictedFolders)+1)
	for dir, on := range m.RestrictedFolders {
		to, _ := underFolder(dir, oldDir, newDir)
		rekeyed[to] = on
	}
	if wasRestricted {
		rekeyed[newDir] = true
	}
	m.RestrictedFolders = rekeyed
	return func() {
		m.RestrictedFolders = previous
		for _, e := range inherited {
			e.Restricted = false
		}
	}
}

// markUnder marks every restricted-but-unmarked file at or below dir and
// returns the ones it marked.
func (m *Manifest) markUnder(dir string) []*Entry {
	var marked []*Entry
	for _, e := range m.Descendants(dir) {
		if !e.Restricted && m.restricted(e) {
			e.Restricted = true
			marked = append(marked, e)
		}
	}
	return marked
}

// ---------------------------------------------------------------------------
// The vault's side
// ---------------------------------------------------------------------------

// RestrictionStatus is what a caller is told about restricted files.
type RestrictionStatus struct {
	// Configured is whether a password for restricted files has been set.
	Configured bool `json:"configured"`
	// Open is whether restricted files can be read right now.
	Open bool `json:"open"`
	// Until is when they close unless one is read first; only while open.
	Until *time.Time `json:"until,omitempty"`
	// IdleSeconds is how far each read moves Until on; only while open.
	IdleSeconds int `json:"idle_seconds,omitempty"`
	// SecondsLeft is Until as a count from now, for a client whose clock is
	// not this machine's; only while open.
	SecondsLeft int `json:"seconds_left,omitempty"`
}

// RestrictionStatus reports whether a password is set and whether restricted
// files are open. Asking is not use: it does not keep them open.
func (v *Vault) RestrictionStatus() (RestrictionStatus, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.dataKey == nil {
		return RestrictionStatus{}, ErrLocked
	}
	return v.restrictionStatusLocked(), nil
}

func (v *Vault) restrictionStatusLocked() RestrictionStatus {
	status := RestrictionStatus{Configured: v.manifest.Restriction != nil}
	if open, until, idle := v.restrict.state(); open {
		status.Open = true
		status.Until = &until
		status.IdleSeconds = int(idle / time.Second)
		status.SecondsLeft = max(1, int(until.Sub(v.restrict.clock())/time.Second))
	}
	return status
}

// SetRestrictionPassword sets the password for restricted files, or changes
// it. Changing it needs the current one; setting the first one needs nothing
// beyond the unlocked vault. Restricted files are left closed either way.
func (v *Vault) SetRestrictionPassword(current, next string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return ErrLocked
	}
	previous := v.manifest.Restriction
	if previous != nil {
		if err := previous.verify(current); err != nil {
			return err
		}
	}
	lock, err := newRestrictionLock(next, time.Now())
	if err != nil {
		return err
	}
	v.manifest.Restriction = lock
	if err := v.persistLocked(); err != nil {
		v.manifest.Restriction = previous
		return err
	}
	v.restrict.close()
	v.restrictEpoch.Add(1)
	return nil
}

// RemoveRestrictionPassword takes the password away. It refuses while anything
// in an open vault is still marked, since that would leave files restricted
// with nothing that opens them.
func (v *Vault) RemoveRestrictionPassword(password string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return ErrLocked
	}
	previous := v.manifest.Restriction
	if previous == nil {
		return ErrNoRestrictionPassword
	}
	if err := previous.verify(password); err != nil {
		return err
	}
	for _, m := range v.manifestsLocked() {
		if m.hasRestrictions() {
			return fmt.Errorf("%w: unmark them first", ErrRestrictionsRemain)
		}
	}
	v.manifest.Restriction = nil
	if err := v.persistLocked(); err != nil {
		v.manifest.Restriction = previous
		return err
	}
	v.restrict.close()
	v.restrictEpoch.Add(1)
	return nil
}

// restrictedIdle is an idle time as asked for, made the default when it is
// zero and refused when it is out of range.
func restrictedIdle(idle time.Duration) (time.Duration, error) {
	switch {
	case idle == 0:
		return DefaultRestrictedIdle, nil
	case idle < time.Minute || idle > MaxRestrictedIdle:
		return 0, fmt.Errorf("restricted files can stay open between a minute and %s unused", MaxRestrictedIdle)
	}
	return idle, nil
}

// OpenRestricted opens restricted files for reading until idle passes with
// none of them read. Zero idle is DefaultRestrictedIdle.
func (v *Vault) OpenRestricted(password string, idle time.Duration) (RestrictionStatus, error) {
	idle, err := restrictedIdle(idle)
	if err != nil {
		return RestrictionStatus{}, err
	}

	// The read lock is enough, and lets reads carry on while the password is
	// stretched: the gate has a lock of its own, and nothing in the index is
	// changed.
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.dataKey == nil {
		return RestrictionStatus{}, ErrLocked
	}
	lock := v.manifest.Restriction
	if lock == nil {
		return RestrictionStatus{}, ErrNoRestrictionPassword
	}
	if err := lock.verify(password); err != nil {
		return RestrictionStatus{}, err
	}
	v.restrict.open(idle)
	return v.restrictionStatusLocked(), nil
}

// CloseRestricted closes restricted files now. A reader already open on one
// stops answering at its next read.
func (v *Vault) CloseRestricted() {
	v.restrict.close()
}

// RestrictMark is what marking or unmarking did.
type RestrictMark struct {
	Path       string `json:"path"`
	Folder     bool   `json:"folder"`
	Restricted bool   `json:"restricted"`
	// Files is how many files changed whether they are marked.
	Files int `json:"files"`
}

// SetRestricted marks a file or folder restricted, or unmarks it.
//
// Marking needs a password to have been set — something restricted with
// nothing that opens it is something nobody can read — and nothing else:
// restricting is never a way to read anything. Unmarking needs restricted
// files to be open, since it is exactly that. A folder is marked with
// everything under it, and unmarked the same way; a file or folder restricted
// by a folder above it is refused with ErrRestrictedByFolder, naming the
// folder to unmark instead.
func (v *Vault) SetRestricted(scope Scope, target string, on bool) (RestrictMark, error) {
	return v.setRestricted(scope, target, on, nil)
}

// setRestricted is SetRestricted for a caller that may hold a grant, which
// stands for restricted files being open when it is what unmarks.
func (v *Vault) setRestricted(scope Scope, target string, on bool, grant *RestrictedGrant) (RestrictMark, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return RestrictMark{}, ErrLocked
	}
	if v.manifest.Restriction == nil && on {
		return RestrictMark{}, ErrNoRestrictionPassword
	}
	m, err := v.manifestForLocked(scope)
	if err != nil {
		return RestrictMark{}, err
	}
	if !on && !v.admitRestricted(grant) {
		return RestrictMark{}, ErrRestricted
	}

	if e := m.ByPath(target); e != nil {
		return v.setFileRestrictedLocked(m, e, on)
	}
	dir := CleanDir(target)
	if dir == "/" {
		return RestrictMark{}, fmt.Errorf("the top folder cannot be restricted; restrict the folders in it")
	}
	if !m.FolderExists(dir) {
		return RestrictMark{}, fmt.Errorf("no such file or folder: %s", target)
	}
	return v.setFolderRestrictedLocked(m, dir, on)
}

func (v *Vault) setFileRestrictedLocked(m *Manifest, e *Entry, on bool) (RestrictMark, error) {
	mark := RestrictMark{Path: e.Path(), Restricted: on}
	if !on {
		if by, under := m.restrictingFolder(e.Dir); under {
			return RestrictMark{}, fmt.Errorf("%w %s", ErrRestrictedByFolder, by)
		}
	}
	if e.Restricted == on {
		return mark, nil
	}
	e.Restricted = on
	if err := v.persistLocked(); err != nil {
		e.Restricted = !on
		return RestrictMark{}, err
	}
	mark.Files = 1
	return mark, nil
}

func (v *Vault) setFolderRestrictedLocked(m *Manifest, dir string, on bool) (RestrictMark, error) {
	mark := RestrictMark{Path: dir, Folder: true, Restricted: on}
	if by, under := m.restrictingFolder(path.Dir(dir)); under && !on {
		return RestrictMark{}, fmt.Errorf("%w %s", ErrRestrictedByFolder, by)
	}

	previousFolders := m.RestrictedFolders
	folders := make(map[string]bool, len(m.RestrictedFolders)+1)
	for stored, set := range m.RestrictedFolders {
		folders[stored] = set
	}
	var changed []*Entry
	if on {
		folders[dir] = true
		for _, e := range m.Descendants(dir) {
			if !e.Restricted {
				e.Restricted = true
				changed = append(changed, e)
			}
		}
	} else {
		// Everything under it goes with it: marks on the folders inside and
		// on the files, whichever way each was marked.
		for stored := range folders {
			if underDir(stored, dir) {
				delete(folders, stored)
			}
		}
		for _, e := range m.Descendants(dir) {
			if e.Restricted {
				e.Restricted = false
				changed = append(changed, e)
			}
		}
	}
	if len(folders) == 0 {
		folders = nil
	}
	m.RestrictedFolders = folders
	if err := v.persistLocked(); err != nil {
		m.RestrictedFolders = previousFolders
		for _, e := range changed {
			e.Restricted = !on
		}
		return RestrictMark{}, err
	}
	mark.Files = len(changed)
	return mark, nil
}

// Restricted reports whether a stored file's contents are restricted.
func (v *Vault) Restricted(id string) (bool, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.dataKey == nil {
		return false, ErrLocked
	}
	scope, e, ok := v.scopeOfEntryLocked(id)
	if !ok {
		return false, fmt.Errorf("no such file: %s", id)
	}
	m, err := v.manifestForLocked(scope)
	if err != nil {
		return false, err
	}
	return m.restricted(e), nil
}

// folderRestrictionLocked names the folder that makes dir restricted — dir
// itself or one above it — or is empty when it is not restricted.
func (v *Vault) folderRestrictionLocked(m *Manifest, dir string) string {
	by, _ := m.restrictingFolder(dir)
	return by
}

// CheckReadable says whether a file can be read right now, the way a read of
// it would: nil, or ErrRestricted. For a caller about to hand out a way to
// read it later — a stream link — so the refusal comes now, where it can be
// shown, rather than in a player. A readable restricted file counts as used.
func (v *Vault) CheckReadable(id string) error {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.dataKey == nil {
		return ErrLocked
	}
	scope, e, ok := v.scopeOfEntryLocked(id)
	if !ok {
		return fmt.Errorf("no such file: %s", id)
	}
	return v.admitLocked(scope, e, nil)
}

// CheckFolderReadable is CheckReadable for everything at or below a folder,
// for a zip or a snapshot of it: nil when every file in it can be read now,
// and otherwise ErrRestricted saying how many cannot.
func (v *Vault) CheckFolderReadable(scope Scope, dir string) error {
	v.mu.RLock()
	defer v.mu.RUnlock()
	m, err := v.manifestForLocked(scope)
	if err != nil {
		return err
	}
	count := 0
	for _, e := range m.Descendants(CleanDir(dir)) {
		if m.restricted(e) {
			count++
		}
	}
	if count == 0 || v.restrict.admit() {
		return nil
	}
	noun := "files"
	if count == 1 {
		noun = "file"
	}
	return fmt.Errorf("%s holds %d restricted %s: %w", CleanDir(dir), count, noun, ErrRestricted)
}

// admitLocked is the gate every content read passes: nil for a file that is
// not restricted, and for a restricted one while restricted files are open
// (which counts as using them); ErrRestricted otherwise. The caller holds at
// least the read lock. A grant, when the reader has one, is asked before the
// vault's own gate; nil is no grant.
func (v *Vault) admitLocked(scope Scope, e *Entry, grant *RestrictedGrant) error {
	m, err := v.manifestForLocked(scope)
	if err != nil {
		return err
	}
	if !m.restricted(e) || v.admitRestricted(grant) {
		return nil
	}
	return fmt.Errorf("%s: %w", e.Path(), ErrRestricted)
}

// hiddenLocked reports whether what is drawn from a file — its thumbnail, a
// folder's picture made from it — is to be left out of a listing now. Asking
// is not use.
func (v *Vault) hiddenLocked(m *Manifest, e *Entry) bool {
	return m.restricted(e) && !v.restrict.isOpen()
}

// inheritRestrictionsLocked marks the files under restricted folders in every
// open index. Called by every index write, before the rows are stamped.
func (v *Vault) inheritRestrictionsLocked() {
	for _, m := range v.manifestsLocked() {
		if m != nil {
			m.inheritRestriction()
		}
	}
}

// internalRead marks a read as the vault's own work on its files — a
// re-encryption, a check, a checksum — which nobody outside sees the bytes of,
// and which restricted files being closed must not stop. Unexported so that
// nothing outside this package can read past the gate.
func internalRead() ReadOption {
	return func(r *ChunkedReader) { r.internal = true }
}

// hiddenIDsLocked is the files in an index whose pictures are to be left out
// now (hiddenLocked), by ID: nil when restricted files are open or none are
// restricted, which is the case almost every listing is in.
func (v *Vault) hiddenIDsLocked(m *Manifest) map[string]bool {
	if v.restrict.isOpen() {
		return nil
	}
	var hidden map[string]bool
	for _, e := range m.Entries {
		if m.restricted(e) {
			if hidden == nil {
				hidden = map[string]bool{}
			}
			hidden[e.ID] = true
		}
	}
	return hidden
}
