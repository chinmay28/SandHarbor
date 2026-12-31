package vault

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"
)

func grant(t *testing.T, v *Vault, idle time.Duration) *RestrictedGrant {
	t.Helper()
	g, err := v.GrantRestricted(restrictPassword, idle)
	if err != nil {
		t.Fatalf("GrantRestricted: %v", err)
	}
	return g
}

func TestAGrantReadsRestrictedFilesAndOpensThemToNobodyElse(t *testing.T) {
	v, _ := restrictedVault(t)
	data := bytes.Repeat([]byte("secret "), 500)
	entry := putFile(t, v, "/", "diary.txt", data)
	mark(t, v, "/diary.txt", true)

	g := grant(t, v, 0)
	for name, open := range map[string]func() (io.ReadSeeker, *Entry, error){
		"OpenReadSeeker": func() (io.ReadSeeker, *Entry, error) { return v.OpenReadSeeker(t.Context(), entry.ID, ReadAs(g)) },
		"OpenSequential": func() (io.ReadSeeker, *Entry, error) { return v.OpenSequential(t.Context(), entry.ID, ReadAs(g)) },
	} {
		body, _, err := open()
		if err != nil {
			t.Fatalf("%s with a grant: %v", name, err)
		}
		if got, err := io.ReadAll(body); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("%s with a grant read %d bytes, %v", name, len(got), err)
		}
	}

	// The vault's own gate has not moved: a reader without the grant is
	// refused, and so is everything that asks the vault whether it may read.
	_, _, err := v.OpenReadSeeker(t.Context(), entry.ID)
	wantRestricted(t, "a read without the grant", err)
	wantRestricted(t, "CheckReadable", v.CheckReadable(entry.ID))
	if status, _ := v.RestrictionStatus(); status.Open {
		t.Fatalf("a grant opened restricted files to everybody: %+v", status)
	}
	// A nil grant is an ordinary read.
	_, _, err = v.OpenReadSeeker(t.Context(), entry.ID, ReadAs(nil))
	wantRestricted(t, "a read with no grant", err)
	// And a file that is not restricted needs none.
	plain := putFile(t, v, "/", "plain.txt", []byte("plain"))
	if _, _, err := v.OpenReadSeeker(t.Context(), plain.ID, ReadAs(nil)); err != nil {
		t.Fatalf("an unrestricted file: %v", err)
	}
}

func TestAGrantIsGivenOnlyForThePassword(t *testing.T) {
	v, _ := restrictedVault(t)
	if _, err := v.GrantRestricted("a guess", 0); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("a wrong password: %v", err)
	}
	if _, err := v.GrantRestricted(restrictPassword, time.Second); err == nil {
		t.Fatal("an idle time of a second was accepted")
	}
	if _, err := v.GrantRestricted(restrictPassword, MaxRestrictedIdle+time.Minute); err == nil {
		t.Fatal("an idle time over the longest was accepted")
	}

	bare, _ := chunkedVault(t, 3, 1024)
	if _, err := bare.GrantRestricted(restrictPassword, 0); !errors.Is(err, ErrNoRestrictionPassword) {
		t.Fatalf("with no password set: %v", err)
	}
}

func TestAGrantLapsesUnusedAndUseKeepsIt(t *testing.T) {
	v, clock := restrictedVault(t)
	entry := putFile(t, v, "/", "a.txt", bytes.Repeat([]byte("a"), 4000))
	mark(t, v, "/a.txt", true)
	g := grant(t, v, 10*time.Minute)

	live, until := g.Live()
	if !live || !until.Equal(clock.at.Add(10*time.Minute)) {
		t.Fatalf("a fresh grant: %v until %v", live, until)
	}
	body, _, err := v.OpenReadSeeker(t.Context(), entry.ID, ReadAs(g))
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 100)

	clock.advance(8 * time.Minute)
	// Asking whether it is live is not use.
	g.Live()
	if _, err := body.Read(buf); err != nil {
		t.Fatalf("8 minutes in: %v", err)
	}
	clock.advance(8 * time.Minute) // 8 since the read
	if _, err := body.Read(buf); err != nil {
		t.Fatalf("a read should have kept the grant: %v", err)
	}
	clock.advance(11 * time.Minute)
	_, err = body.Read(buf)
	wantRestricted(t, "a read 11 idle minutes on", err)
	if live, _ := g.Live(); live {
		t.Fatal("the grant is live after its idle time")
	}
	_, _, err = v.OpenReadSeeker(t.Context(), entry.ID, ReadAs(g))
	wantRestricted(t, "opening with a lapsed grant", err)
}

func TestAGrantEndsWhenRevokedWhenThePasswordChangesAndWhenTheVaultLocks(t *testing.T) {
	ended := map[string]func(t *testing.T, v *Vault, g *RestrictedGrant) *Vault{
		"revoked": func(t *testing.T, v *Vault, g *RestrictedGrant) *Vault { g.Revoke(); return v },
		"the password changed": func(t *testing.T, v *Vault, g *RestrictedGrant) *Vault {
			if err := v.SetRestrictionPassword(restrictPassword, "another one"); err != nil {
				t.Fatal(err)
			}
			return v
		},
		"the vault locked": func(t *testing.T, v *Vault, g *RestrictedGrant) *Vault { return reopen(t, v) },
	}
	for name, end := range ended {
		t.Run(name, func(t *testing.T) {
			v, _ := restrictedVault(t)
			entry := putFile(t, v, "/", "a.txt", bytes.Repeat([]byte("a"), 4000))
			mark(t, v, "/a.txt", true)
			g := grant(t, v, 0)
			body, _, err := v.OpenReadSeeker(t.Context(), entry.ID, ReadAs(g))
			if err != nil {
				t.Fatal(err)
			}

			after := end(t, v, g)
			if live, _ := g.Live(); live {
				t.Error("the grant is still live")
			}
			if after == v {
				// A reader handed out under it stops at its next read.
				_, err = body.Read(make([]byte, 100))
				wantRestricted(t, "a reader already open", err)
			}
			_, _, err = after.OpenReadSeeker(t.Context(), entry.ID, ReadAs(g))
			wantRestricted(t, "opening with the ended grant", err)
			_, err = g.Unrestrict(MainScope, "/a.txt")
			if err == nil {
				t.Error("the ended grant unmarked a file")
			}
		})
	}
}

func TestAGrantFromOneVaultIsNoGoodAtAnother(t *testing.T) {
	v, _ := restrictedVault(t)
	other, _ := restrictedVault(t)
	entry := putFile(t, other, "/", "a.txt", []byte("a"))
	mark(t, other, "/a.txt", true)

	_, _, err := other.OpenReadSeeker(t.Context(), entry.ID, ReadAs(grant(t, v, 0)))
	wantRestricted(t, "a grant from another vault", err)
}

func TestAGrantShowsAThumbnailAndUnmarks(t *testing.T) {
	v, _ := restrictedVault(t)
	entry := putFile(t, v, "/pics", "hidden.jpg", []byte("a picture"))
	if err := v.SetThumb(t.Context(), entry.ID, []byte("tiny jpeg")); err != nil {
		t.Fatal(err)
	}
	inFolder := putFile(t, v, "/pics/album", "b.jpg", []byte("b"))
	mark(t, v, "/pics/hidden.jpg", true)
	mark(t, v, "/pics/album", true)
	g := grant(t, v, 0)

	if got, err := v.Thumb(t.Context(), entry.ID, ReadAs(g)); err != nil || string(got) != "tiny jpeg" {
		t.Fatalf("Thumb with a grant: %q %v", got, err)
	}
	_, err := v.Thumb(t.Context(), entry.ID)
	wantRestricted(t, "Thumb without one", err)
	// Listings are for everybody, and still leave it out.
	if ids := v.ThumbIDs(MainScope, "/pics"); len(ids) != 0 {
		t.Fatalf("ThumbIDs: %v", ids)
	}

	if _, err := g.Unrestrict(MainScope, "/pics/album/b.jpg"); !errors.Is(err, ErrRestrictedByFolder) {
		t.Fatalf("unmarking a file a folder restricts: %v", err)
	}
	if got, err := g.Unrestrict(MainScope, "/pics/hidden.jpg"); err != nil || got.Files != 1 || got.Restricted {
		t.Fatalf("Unrestrict: %+v %v", got, err)
	}
	if err := v.CheckReadable(entry.ID); err != nil {
		t.Fatalf("the unmarked file: %v", err)
	}
	wantRestricted(t, "the file still in a restricted folder", v.CheckReadable(inFolder.ID))

	var none *RestrictedGrant
	if _, err := none.Unrestrict(MainScope, "/pics/album"); !errors.Is(err, ErrRestricted) {
		t.Fatalf("unmarking with no grant: %v", err)
	}
	if live, _ := none.Live(); live {
		t.Fatal("no grant is live")
	}
	none.Revoke()
}
