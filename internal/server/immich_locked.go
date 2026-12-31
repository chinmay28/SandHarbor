package server

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/chinmay28/SandHarbor/internal/immich"
	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Immich's locked folder, answered from the vault's restricted files.
//
// The two are the same idea — files that are listed and not read until a
// second secret is given — and are tied together here:
//
//	Immich                         the vault
//	the PIN                        the restricted-files password
//	a locked asset                 a restricted picture or video
//	a session that gave the PIN    a vault.RestrictedGrant held for it
//
// What differs is whose the unlocking is. Opening restricted files in SAND
// Vault opens them for everybody at the vault. An Immich session that gives
// the PIN is given a grant of its own and reads with it, and the vault's gate
// is not touched: a phone unlocking its locked folder opens nothing on the
// browser, the drive or another phone. Nor does it work the other way round —
// restricted files opened in SAND Vault's page are still locked to an Immich
// session that has not given the PIN, since what a phone is shown it keeps.
//
// Immich's apps only ever send six digits. A restricted-files password that
// is anything else is one they cannot type: the folder then shows as locked
// with a PIN set and no PIN opens it, until the password is changed in SAND
// Vault to six digits.

// immichLocks is which Immich sessions have unlocked the locked folder, and
// the guard on guessing at its PIN. The zero value is ready.
type immichLocks struct {
	guard pinGuard

	mu     sync.Mutex
	grants map[string]*vault.RestrictedGrant
}

// of is the session's grant if it has one that is still good, or nil.
func (k *immichLocks) of(token string) *vault.RestrictedGrant {
	if token == "" {
		return nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	g := k.grants[token]
	if live, _ := g.Live(); !live {
		delete(k.grants, token)
		return nil
	}
	return g
}

// hold keeps a grant for a session, ending the one it had, and forgets the
// grants of other sessions that have lapsed since: a session that ended
// without saying so leaves nothing behind for longer than its idle time.
func (k *immichLocks) hold(token string, g *vault.RestrictedGrant) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.grants == nil {
		k.grants = map[string]*vault.RestrictedGrant{}
	}
	for held, old := range k.grants {
		if live, _ := old.Live(); !live || held == token {
			old.Revoke()
			delete(k.grants, held)
		}
	}
	k.grants[token] = g
}

// drop ends a session's grant: it locked the folder, or signed out.
func (k *immichLocks) drop(token string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.grants[token].Revoke()
	delete(k.grants, token)
}

// pinGuard slows guessing at a PIN. Six digits is a million guesses, and
// anybody with a session may make them; so after a few wrong ones in a row
// the next is not weighed until a wait has passed, and the wait doubles with
// each further wrong one. A right one clears it. One try is weighed at a
// time, which also keeps a burst of them from each stretching a password at
// once.
//
// It is one guard for the library, not one per session: sessions are free to
// whoever has the vault's password, so a guard per session would be no guard.
type pinGuard struct {
	mu sync.Mutex
	// wrong is how many wrong tries have come in a row, and after when the
	// next may be weighed.
	wrong int
	after time.Time
	// now is the clock, for tests; nil is time.Now.
	now func() time.Time
}

const (
	// pinFreeTries is how many wrong PINs in a row cost nothing.
	pinFreeTries = 5
	// pinFirstWait is the wait after the first wrong PIN past those, and
	// pinLongestWait what the doubling stops at.
	pinFirstWait   = 30 * time.Second
	pinLongestWait = 15 * time.Minute
)

// errPINWait is a try refused unweighed because of the wrong ones before it.
var errPINWait = errors.New("too many wrong PINs")

// try weighs one PIN by calling check, unless a wait is running. check's
// error is returned as it is; vault.ErrWrongPassword is what counts as a
// wrong PIN, and any other outcome but success leaves the count alone.
func (g *pinGuard) try(check func() error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if g.now != nil {
		now = g.now()
	}
	if wait := g.after.Sub(now); wait > 0 {
		return fmt.Errorf("%w: try again in %s", errPINWait, wait.Round(time.Second))
	}
	err := check()
	switch {
	case err == nil:
		g.wrong, g.after = 0, time.Time{}
	case errors.Is(err, vault.ErrWrongPassword):
		g.wrong++
		if over := g.wrong - pinFreeTries; over >= 0 {
			wait := pinLongestWait
			if over < 5 { // 30s << 5 is already past the longest
				wait = pinFirstWait << over
			}
			g.after = now.Add(wait)
		}
	}
	return err
}

// lockError puts a vault's answer about restricted files in the protocol's
// terms.
func lockError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, vault.ErrWrongPassword):
		return immich.ErrWrongPIN
	case errors.Is(err, errPINWait),
		errors.Is(err, vault.ErrNoRestrictionPassword),
		errors.Is(err, vault.ErrRestrictionsRemain),
		errors.Is(err, vault.ErrRestrictedByFolder):
		return fmt.Errorf("%w: %v", immich.ErrInvalid, err)
	case errors.Is(err, vault.ErrRestricted):
		return immich.ErrNotElevated
	}
	return immichError(err)
}

// open is the vault, unlocked.
func (l *immichLibrary) open() (*vault.Vault, error) {
	v, err := l.s.Vault()
	if err != nil {
		return nil, err
	}
	if !v.Unlocked() {
		return nil, immich.ErrLocked
	}
	return v, nil
}

// grant is the leave to read restricted files that the session asking holds,
// or nil.
func (l *immichLibrary) grant(ctx context.Context) *vault.RestrictedGrant {
	return l.s.immichLocks.of(immich.SessionOf(ctx))
}

// reads is how the session asking reads a file: with its grant, if it has
// unlocked the locked folder, and as anybody would if it has not.
func (l *immichLibrary) reads(ctx context.Context) vault.ReadOption {
	return vault.ReadAs(l.grant(ctx))
}

func (l *immichLibrary) LockState(ctx context.Context) (immich.LockState, error) {
	v, err := l.open()
	if err != nil {
		return immich.LockState{}, err
	}
	status, err := v.RestrictionStatus()
	if err != nil {
		return immich.LockState{}, immichError(err)
	}
	state := immich.LockState{PIN: status.Configured}
	state.Unlocked, state.Until = l.grant(ctx).Live()
	return state, nil
}

// SetPIN sets the restricted-files password. Every session that had unlocked
// the folder has to give the new one: the vault ends their grants.
func (l *immichLibrary) SetPIN(ctx context.Context, current, next string) error {
	v, err := l.open()
	if err != nil {
		return err
	}
	return lockError(l.s.immichLocks.guard.try(func() error {
		return v.SetRestrictionPassword(current, next)
	}))
}

func (l *immichLibrary) RemovePIN(ctx context.Context, pin string) error {
	v, err := l.open()
	if err != nil {
		return err
	}
	return lockError(l.s.immichLocks.guard.try(func() error {
		return v.RemoveRestrictionPassword(pin)
	}))
}

func (l *immichLibrary) Unlock(ctx context.Context, pin string) (immich.LockState, error) {
	token := immich.SessionOf(ctx)
	if token == "" {
		return immich.LockState{}, immich.ErrNotElevated
	}
	v, err := l.open()
	if err != nil {
		return immich.LockState{}, err
	}
	var g *vault.RestrictedGrant
	err = l.s.immichLocks.guard.try(func() (err error) {
		g, err = v.GrantRestricted(pin, 0)
		return err
	})
	if err != nil {
		return immich.LockState{}, lockError(err)
	}
	l.s.immichLocks.hold(token, g)
	return l.LockState(ctx)
}

func (l *immichLibrary) Lock(ctx context.Context) error {
	l.s.immichLocks.drop(immich.SessionOf(ctx))
	return nil
}

// SetLocked marks pictures restricted, or unmarks them. Immich asks a session
// to have unlocked the folder for either, which for marking is more than the
// vault asks; it is kept to, since a session that may lock a picture it
// cannot then see is one that can lose it by a slip of the thumb.
//
// A picture restricted by the folder it is in cannot be unmarked alone, and
// is refused by name: its folder is unrestricted in SAND Vault.
func (l *immichLibrary) SetLocked(ctx context.Context, ids []string, locked bool) error {
	g := l.grant(ctx)
	if g == nil {
		return immich.ErrNotElevated
	}
	for _, id := range ids {
		// An ID that names no picture is skipped, as a delete skips it.
		v, e, a, err := l.media(ctx, id)
		if err != nil || a.Locked == locked {
			continue
		}
		if locked {
			_, err = v.SetRestricted(immichScope, e.Path(), true)
		} else {
			_, err = g.Unrestrict(immichScope, e.Path())
		}
		if err != nil {
			return lockError(fmt.Errorf("%s: %w", e.Name, err))
		}
	}
	return nil
}
