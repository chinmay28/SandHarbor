package vault

import (
	"time"
)

// A grant to read restricted files.
//
// Opening restricted files (OpenRestricted) opens them for everybody who
// reaches the vault: the browser that asked, and with it the drive, the TV
// and every other page. That is right for somebody sitting at the vault, and
// wrong for a front end with sessions of its own — a phone that gives a PIN
// should be shown its locked pictures without the same pictures opening on
// every other screen in the house.
//
// A RestrictedGrant is that narrower leave. It is given for the restricted-
// files password and held by whoever asked; a read made with it (ReadAs)
// passes the gate, a read made without it is refused as before, and the
// vault's own gate is never touched. Like the gate it stays good while it is
// used and lapses once it has not been for its idle time.
//
// It cannot be made any other way: the type has no exported fields and the
// only constructor checks the password. So holding one is proof of having
// been given it, and nothing outside this package can read past the gate
// without the password — which is what internalRead being unexported is for.

// RestrictedGrant is leave to read restricted files, held by one caller. The
// nil grant is no leave at all, and every method is safe to call on it.
type RestrictedGrant struct {
	v *Vault
	// epoch is the vault's restrictEpoch when the grant was given. The vault
	// moves it on when it locks and when the password changes, and a grant
	// from before is dead.
	epoch uint64
	gate  restrictGate
}

// GrantRestricted gives leave to read restricted files to the caller alone,
// for their password. It lapses once idle has passed with nothing read under
// it — zero is DefaultRestrictedIdle — and ends when it is revoked, when the
// vault locks, or when the password is changed or removed. Restricted files
// stay closed to every reader that does not hold it.
func (v *Vault) GrantRestricted(password string, idle time.Duration) (*RestrictedGrant, error) {
	idle, err := restrictedIdle(idle)
	if err != nil {
		return nil, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.dataKey == nil {
		return nil, ErrLocked
	}
	lock := v.manifest.Restriction
	if lock == nil {
		return nil, ErrNoRestrictionPassword
	}
	if err := lock.verify(password); err != nil {
		return nil, err
	}
	g := &RestrictedGrant{v: v, epoch: v.restrictEpoch.Load()}
	// The grant keeps the vault's time, so that one clock decides both.
	g.gate.now = v.restrict.clock
	g.gate.open(idle)
	return g, nil
}

// current reports whether the grant is one this vault gave and has not since
// ended wholesale.
func (g *RestrictedGrant) current(v *Vault) bool {
	return g != nil && g.v == v && g.epoch == v.restrictEpoch.Load()
}

// admit reports whether the grant lets a read through, counting the asking
// as use.
func (g *RestrictedGrant) admit(v *Vault) bool {
	return g.current(v) && g.gate.admit()
}

// Live reports whether the grant still lets reads through, and until when
// unless it is used first. Asking is not use.
func (g *RestrictedGrant) Live() (live bool, until time.Time) {
	if g == nil || !g.current(g.v) {
		return false, time.Time{}
	}
	live, until, _ = g.gate.state()
	return live, until
}

// Revoke ends the grant. A reader already open under it stops answering at
// its next read.
func (g *RestrictedGrant) Revoke() {
	if g != nil {
		g.gate.close()
	}
}

// Unrestrict unmarks a file or folder, as SetRestricted does when restricted
// files are open: unmarking is a read, and the grant is leave to read. It
// refuses with ErrRestricted once the grant has ended, and with
// ErrRestrictedByFolder for something a folder above keeps restricted.
func (g *RestrictedGrant) Unrestrict(scope Scope, target string) (RestrictMark, error) {
	if g == nil {
		return RestrictMark{}, ErrRestricted
	}
	return g.v.setRestricted(scope, target, false, g)
}

// admitRestricted is the gate as one reader meets it: its own grant if it
// has a good one, and otherwise whether restricted files are open to all.
// Either counts as use of the one that answered.
func (v *Vault) admitRestricted(grant *RestrictedGrant) bool {
	return grant.admit(v) || v.restrict.admit()
}

// ReadAs reads with a grant: a restricted file is opened, and goes on being
// read, for as long as the grant is good, whether or not restricted files are
// open to anybody else. A nil grant is an ordinary read.
func ReadAs(grant *RestrictedGrant) ReadOption {
	return func(r *ChunkedReader) { r.grant = grant }
}

// grantOf is the grant a set of read options carries, for the reads that are
// not made through a ChunkedReader.
func grantOf(opts []ReadOption) *RestrictedGrant {
	if len(opts) == 0 {
		return nil
	}
	var r ChunkedReader
	for _, opt := range opts {
		opt(&r)
	}
	return r.grant
}
