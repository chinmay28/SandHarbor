package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

const immichPIN = "246810"

// again signs a second Immich client in to the same vault: another phone.
func (i *immichClient) again() *immichClient {
	i.t.Helper()
	other := &immichClient{t: i.t, c: i.c, handler: i.handler}
	var login struct {
		AccessToken string `json:"accessToken"`
	}
	if w := other.post(http.MethodPost, "/api/auth/login", `{"email":"me@example.com","password":"`+immichPassword+`"}`, &login); w.Code != http.StatusCreated {
		i.t.Fatalf("a second login: %d %s", w.Code, w.Body.String())
	}
	other.token = login.AccessToken
	return other
}

// setPIN sets the locked folder's PIN from Immich, which is the vault's
// password for restricted files.
func (i *immichClient) setPIN() {
	i.t.Helper()
	if w := i.post(http.MethodPost, "/api/auth/pin-code", `{"pinCode":"`+immichPIN+`"}`, nil); w.Code != http.StatusNoContent {
		i.t.Fatalf("setting a PIN: %d %s", w.Code, w.Body.String())
	}
}

func (i *immichClient) unlock(pin string) int {
	i.t.Helper()
	return i.post(http.MethodPost, "/api/auth/session/unlock", `{"pinCode":"`+pin+`"}`, nil).Code
}

// elevated is whether the session is said to have unlocked the folder.
func (i *immichClient) elevated() bool {
	i.t.Helper()
	var status struct {
		PIN        bool `json:"pinCode"`
		IsElevated bool `json:"isElevated"`
	}
	i.get("/api/auth/status", &status)
	return status.IsElevated
}

// lockedIDs is the locked folder as the session is shown it, and the status
// it was answered with.
func (i *immichClient) lockedIDs() ([]string, int) {
	i.t.Helper()
	w := i.send(http.MethodGet, "/api/timeline/buckets?visibility=locked", nil, "")
	if w.Code != http.StatusOK {
		return nil, w.Code
	}
	var buckets immichBuckets
	json.Unmarshal(w.Body.Bytes(), &buckets)
	var ids []string
	for _, b := range buckets {
		var month immichBucket
		i.get("/api/timeline/bucket?visibility=locked&timeBucket="+b.TimeBucket, &month)
		ids = append(ids, month.ID...)
	}
	return ids, w.Code
}

// vaultSaysOpen is whether restricted files are open to everybody at the
// vault, which no Immich session's unlocking should make them.
func (c *testClient) vaultSaysOpen() bool {
	c.t.Helper()
	_, status := c.json(http.MethodGet, "/api/restricted", nil)
	return status["open"] == true
}

func TestImmichPINIsTheRestrictedFilesPassword(t *testing.T) {
	i := newImmichClient(t)
	c := i.c
	var status struct {
		PIN bool `json:"pinCode"`
	}
	if i.get("/api/auth/status", &status); status.PIN {
		t.Fatal("a new vault is said to have a PIN")
	}
	if code := i.unlock(immichPIN); code != http.StatusBadRequest {
		t.Errorf("unlocking with no PIN set: %d", code)
	}
	i.setPIN()
	if i.get("/api/auth/status", &status); !status.PIN {
		t.Error("the PIN is not said to be set")
	}
	// It is the password SAND Vault's own page opens restricted files with.
	if w, body := c.json(http.MethodPost, "/api/restricted/open", map[string]any{"password": immichPIN}); w.Code != http.StatusOK {
		t.Fatalf("opening restricted files with the PIN: %d %v", w.Code, body)
	}
	c.json(http.MethodPost, "/api/restricted/close", nil)

	// And one set there that is not six digits is one Immich's app cannot
	// give: the folder has a PIN, and none opens it.
	if w, body := c.json(http.MethodPost, "/api/restricted/password", map[string]any{"current": immichPIN, "password": apiRestrictedPassword}); w.Code != http.StatusOK {
		t.Fatalf("changing the password: %d %v", w.Code, body)
	}
	if i.get("/api/auth/status", &status); !status.PIN {
		t.Error("a password set in SAND Vault is not a PIN to Immich")
	}
	if code := i.unlock(immichPIN); code != http.StatusBadRequest {
		t.Errorf("the old PIN: %d", code)
	}
}

func TestImmichUnlocksTheLockedFolderForOneSessionAndNobodyElse(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	day := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	noteBytes := picture(t, 30, 20, 2)
	lake, _, _ := i.upload("lake.jpg", picture(t, 30, 20, 1), day)
	note, _, _ := i.upload("note.jpg", noteBytes, day)
	i.setPIN()
	i.restrict("/Photos/2026/December/note.jpg")
	other := i.again()

	if code := i.unlock("000000"); code != http.StatusBadRequest || i.elevated() {
		t.Fatalf("a wrong PIN: %d, elevated %v", code, i.elevated())
	}
	if code := i.unlock(immichPIN); code != http.StatusNoContent || !i.elevated() {
		t.Fatalf("unlocking: %d, elevated %v", code, i.elevated())
	}

	// This session is shown the folder, and what is in it.
	if ids, code := i.lockedIDs(); code != http.StatusOK || len(ids) != 1 || ids[0] != note {
		t.Errorf("the locked folder: %d %v", code, ids)
	}
	var asset struct{ Visibility string }
	if i.get("/api/assets/"+note, &asset); asset.Visibility != "locked" {
		t.Errorf("the locked picture is said to be on the %q", asset.Visibility)
	}
	if w := i.send(http.MethodGet, "/api/assets/"+note+"/original", nil, ""); w.Code != http.StatusOK || w.Body.String() != string(noteBytes) {
		t.Errorf("the locked picture's bytes: %d, %d of them", w.Code, w.Body.Len())
	}
	for _, size := range []string{"thumbnail", "preview"} {
		w := i.send(http.MethodGet, "/api/assets/"+note+"/thumbnail?size="+size, nil, "")
		if w.Code != http.StatusOK {
			t.Fatalf("the locked picture's %s: %d %s", size, w.Code, w.Body.String())
		}
		if width, height := sizeOf(t, w.Body.Bytes()); width != 30 || height != 20 {
			t.Errorf("the locked picture's %s is %dx%d", size, width, height)
		}
	}
	// The timeline is still the rest.
	var buckets immichBuckets
	if i.get("/api/timeline/buckets", &buckets); len(buckets) != 1 || buckets[0].Count != 1 {
		t.Errorf("the timeline: %+v", buckets)
	}

	// Nobody else is: not the other phone, and not whoever is at the vault.
	if _, code := other.lockedIDs(); code != http.StatusUnauthorized || other.elevated() {
		t.Errorf("another session's locked folder: %d, elevated %v", code, other.elevated())
	}
	for _, path := range []string{"", "/original", "/thumbnail"} {
		if w := other.send(http.MethodGet, "/api/assets/"+note+path, nil, ""); w.Code != http.StatusBadRequest {
			t.Errorf("another session's GET %s: %d", path, w.Code)
		}
	}
	if c.vaultSaysOpen() {
		t.Error("an Immich session's PIN opened restricted files at the vault")
	}
	v, _ := c.server.Vault()
	if err := v.CheckReadable(note); !errors.Is(err, vault.ErrRestricted) {
		t.Errorf("the vault would hand the file out: %v", err)
	}
	// Nor the other way: restricted files opened at the vault are not
	// unlocked for a phone.
	c.json(http.MethodPost, "/api/restricted/open", map[string]any{"password": immichPIN})
	if _, code := other.lockedIDs(); code != http.StatusUnauthorized {
		t.Errorf("another session's locked folder with the vault's open: %d", code)
	}
	c.json(http.MethodPost, "/api/restricted/close", nil)
	if !i.elevated() {
		t.Error("closing restricted files at the vault locked the phone's folder")
	}

	// Locking is as narrow as unlocking was.
	other.unlock(immichPIN)
	if w := i.post(http.MethodPost, "/api/auth/session/lock", ``, nil); w.Code != http.StatusNoContent || i.elevated() {
		t.Errorf("locking: %d, elevated %v", w.Code, i.elevated())
	}
	if w := i.send(http.MethodGet, "/api/assets/"+note+"/original", nil, ""); w.Code != http.StatusBadRequest {
		t.Errorf("the locked picture after locking: %d", w.Code)
	}
	if !other.elevated() {
		t.Error("one session locking locked another's")
	}
	// Signing out ends what the session had unlocked, and a change of PIN
	// ends what every session had.
	i.unlock(immichPIN)
	if w := other.post(http.MethodPut, "/api/auth/pin-code", `{"pinCode":"`+immichPIN+`","newPinCode":"135790"}`, nil); w.Code != http.StatusNoContent {
		t.Fatalf("changing the PIN: %d %s", w.Code, w.Body.String())
	}
	if i.elevated() || other.elevated() {
		t.Error("a session is still unlocked under the old PIN")
	}
	if code := other.unlock("135790"); code != http.StatusNoContent {
		t.Fatalf("the new PIN: %d", code)
	}
	token := other.token
	other.post(http.MethodPost, "/api/auth/logout", ``, nil)
	if c.server.immichLocks.of(token) != nil {
		t.Error("a session that signed out left its unlocking behind")
	}
	_ = lake
}

func TestImmichMovesPicturesIntoTheLockedFolderAndOut(t *testing.T) {
	inUTC(t)
	i := newImmichClient(t)
	c := i.c
	day := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	lake, _, _ := i.upload("lake.jpg", picture(t, 30, 20, 1), day)
	hill, _, _ := i.upload("hill.jpg", picture(t, 30, 20, 2), day)
	c.mkdir("/Photos/private")
	inFolder, _ := c.uploadInto("", "safe.jpg", "/Photos/private", picture(t, 30, 20, 3))["id"].(string)
	var album immichAlbum
	i.post(http.MethodPost, "/api/albums", `{"albumName":"Trip","assetIds":["`+lake+`","`+hill+`"]}`, &album)
	move := func(visibility string, ids ...string) (int, string) {
		t.Helper()
		w := i.post(http.MethodPut, "/api/assets", `{"ids":["`+strings.Join(ids, `","`)+`"],"visibility":"`+visibility+`"}`, nil)
		return w.Code, w.Body.String()
	}
	restricted := func(id string) bool {
		t.Helper()
		v, _ := c.server.Vault()
		is, err := v.Restricted(id)
		if err != nil {
			t.Fatal(err)
		}
		return is
	}

	// Not before a PIN, and not before giving it.
	if code, _ := move("locked", lake); code != http.StatusUnauthorized {
		t.Errorf("a move with no PIN: %d", code)
	}
	i.setPIN()
	if code, _ := move("locked", lake); code != http.StatusUnauthorized || restricted(lake) {
		t.Errorf("a move before unlocking: %d", code)
	}
	i.unlock(immichPIN)

	if code, body := move("locked", lake, "not-an-id"); code != http.StatusNoContent {
		t.Fatalf("the move: %d %s", code, body)
	}
	if !restricted(lake) || restricted(hill) {
		t.Fatal("the vault does not have lake.jpg, and it alone, restricted")
	}
	// It is the vault's mark: SAND Vault lists the file as restricted.
	_, listing := c.json(http.MethodGet, "/api/files?path=/Photos/2026/December", nil)
	marked := map[string]bool{}
	for _, f := range listing["files"].([]any) {
		file := f.(map[string]any)
		marked[file["name"].(string)] = file["restricted"] == true
	}
	if !marked["lake.jpg"] || marked["hill.jpg"] {
		t.Errorf("SAND Vault's listing: %v", marked)
	}
	// Out of the timeline and the album, into the folder.
	if ids, _ := i.lockedIDs(); len(ids) != 1 || ids[0] != lake {
		t.Errorf("the locked folder: %v", ids)
	}
	var got immichAlbum
	if i.get("/api/albums/"+album.ID, &got); got.AssetCount != 1 {
		t.Errorf("the album counts %d", got.AssetCount)
	}
	var added []struct{ Success bool }
	i.post(http.MethodPut, "/api/albums/"+album.ID+"/assets", `{"ids":["`+lake+`"]}`, &added)
	if len(added) != 1 || added[0].Success {
		t.Errorf("adding a locked picture to an album: %+v", added)
	}

	// A folder SAND Vault restricted is a locked folder's worth of pictures,
	// and one of them is not let out on its own.
	i.restrict("/Photos/private")
	if ids, _ := i.lockedIDs(); len(ids) != 2 {
		t.Errorf("the locked folder with a restricted folder's picture: %v", ids)
	}
	if code, body := move("timeline", inFolder); code != http.StatusBadRequest || !strings.Contains(body, "/Photos/private") || !restricted(inFolder) {
		t.Errorf("moving out a picture its folder restricts: %d %s", code, body)
	}

	if code, body := move("timeline", lake, hill); code != http.StatusNoContent || restricted(lake) {
		t.Fatalf("the move back: %d %s", code, body)
	}
	if i.get("/api/albums/"+album.ID, &got); got.AssetCount != 2 {
		t.Errorf("the album afterwards counts %d: SAND Gallery's album kept the picture", got.AssetCount)
	}

	// What is in the folder can be erased from it, by the session that has
	// unlocked it and by no other.
	other := i.again()
	other.post(http.MethodDelete, "/api/assets", `{"ids":["`+inFolder+`"]}`, nil)
	if names := c.names("/Photos/private"); names != "safe.jpg" {
		t.Fatalf("a session that had not unlocked the folder erased from it: %q", names)
	}
	i.post(http.MethodDelete, "/api/assets", `{"ids":["`+inFolder+`"]}`, nil)
	c.pollEraseRuns(t)
	if names := c.names("/Photos/private"); names != "" {
		t.Errorf("after the delete /Photos/private holds %q", names)
	}
}

func TestImmichWrongPINsAreSlowedDown(t *testing.T) {
	i := newImmichClient(t)
	i.setPIN()
	now := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	i.c.server.immichLocks.guard.now = func() time.Time { return now }

	for n := 1; n <= pinFreeTries; n++ {
		if w := i.post(http.MethodPost, "/api/auth/session/unlock", `{"pinCode":"000000"}`, nil); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Wrong PIN code") {
			t.Fatalf("wrong PIN %d: %d %s", n, w.Code, w.Body.String())
		}
	}
	// The right one is now not weighed either, by this session or a new one.
	for _, who := range []*immichClient{i, i.again()} {
		if w := who.post(http.MethodPost, "/api/auth/session/unlock", `{"pinCode":"`+immichPIN+`"}`, nil); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "try again in 30s") {
			t.Fatalf("the right PIN inside the wait: %d %s", w.Code, w.Body.String())
		}
	}
	now = now.Add(31 * time.Second)
	if code := i.unlock(immichPIN); code != http.StatusNoContent {
		t.Fatalf("the right PIN after the wait: %d", code)
	}
}

func TestPINGuardWaitsLongerEachTimeAndForgetsOnSuccess(t *testing.T) {
	now := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	g := pinGuard{now: func() time.Time { return now }}
	weighed := 0
	wrong := func() error { weighed++; return vault.ErrWrongPassword }
	right := func() error { weighed++; return nil }

	for n := 0; n < pinFreeTries-1; n++ {
		if err := g.try(wrong); !errors.Is(err, vault.ErrWrongPassword) {
			t.Fatalf("free try %d: %v", n, err)
		}
	}
	// A right one inside the free tries starts the count again.
	if err := g.try(right); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < pinFreeTries; n++ {
		if err := g.try(wrong); !errors.Is(err, vault.ErrWrongPassword) {
			t.Fatalf("free try %d after a right one: %v", n, err)
		}
	}

	for _, wait := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		before := weighed
		if err := g.try(right); !errors.Is(err, errPINWait) || weighed != before {
			t.Fatalf("a try inside a wait of %s: %v, weighed %v", wait, err, weighed != before)
		}
		now = now.Add(wait - time.Second)
		if err := g.try(right); !errors.Is(err, errPINWait) {
			t.Fatalf("a try a second short of %s: %v", wait, err)
		}
		now = now.Add(time.Second)
		if err := g.try(wrong); !errors.Is(err, vault.ErrWrongPassword) {
			t.Fatalf("a try after %s: %v", wait, err)
		}
	}
	// An error that is not a wrong PIN neither counts nor clears.
	now = now.Add(15 * time.Minute)
	other := errors.New("the vault is locked")
	if err := g.try(func() error { return other }); err != other {
		t.Fatal(err)
	}
	if err := g.try(right); err != nil {
		t.Fatalf("after an error that was not a wrong PIN: %v", err)
	}
	if err := g.try(wrong); !errors.Is(err, vault.ErrWrongPassword) || g.wrong != 1 {
		t.Fatalf("after a right one: %v, %d wrong", err, g.wrong)
	}
}
