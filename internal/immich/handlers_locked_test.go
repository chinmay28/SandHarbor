package immich

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// as is the rig signed in a second time: another phone, with the same
// library and a session of its own.
func (r *rig) as(t *testing.T) *rig {
	t.Helper()
	token, err := r.sessions.Login(rigPassword)
	if err != nil {
		t.Fatal(err)
	}
	other := *r
	other.token = token
	return &other
}

type authStatus struct {
	PIN        bool   `json:"pinCode"`
	Password   bool   `json:"password"`
	IsElevated bool   `json:"isElevated"`
	Expires    string `json:"pinExpiresAt"`
}

func (r *rig) status() authStatus {
	r.t.Helper()
	return decode[authStatus](r.t, r.do(http.MethodGet, "/api/auth/status", nil), http.StatusOK)
}

func (r *rig) unlock(pin string) *httptest.ResponseRecorder {
	r.t.Helper()
	return r.json(http.MethodPost, "/api/auth/session/unlock", `{"pinCode":"`+pin+`"}`)
}

func wantStatus(t *testing.T, what string, w *httptest.ResponseRecorder, status int, message string) {
	t.Helper()
	if w.Code != status || !strings.Contains(w.Body.String(), message) {
		t.Errorf("%s: %d %s, want %d %q", what, w.Code, w.Body.String(), status, message)
	}
}

func TestAPINIsSetOnceChangedWithItselfAndRemovedWithItself(t *testing.T) {
	r := newRig(t)
	if got := r.status(); got.PIN || got.IsElevated || !got.Password {
		t.Fatalf("before a PIN: %+v", got)
	}
	for _, pin := range []string{"", "12345", "1234567", "12a456", "１２３４５６"} {
		wantStatus(t, "a PIN of "+pin, r.json(http.MethodPost, "/api/auth/pin-code", `{"pinCode":"`+pin+`"}`),
			http.StatusBadRequest, "six digits")
	}
	if w := r.json(http.MethodPost, "/api/auth/pin-code", `{"pinCode":"123456"}`); w.Code != http.StatusNoContent {
		t.Fatalf("setting a PIN: %d %s", w.Code, w.Body.String())
	}
	if got := r.status(); !got.PIN || got.IsElevated {
		t.Fatalf("after a PIN: %+v", got)
	}
	wantStatus(t, "a second PIN", r.json(http.MethodPost, "/api/auth/pin-code", `{"pinCode":"654321"}`),
		http.StatusBadRequest, "already has a PIN")

	wantStatus(t, "a change with the wrong PIN",
		r.json(http.MethodPut, "/api/auth/pin-code", `{"pinCode":"000000","newPinCode":"654321"}`),
		http.StatusBadRequest, "Wrong PIN code")
	// Immich lets the account's password stand in for a forgotten PIN. A
	// library does not, and says so rather than answering as if it were wrong.
	wantStatus(t, "a change with the password",
		r.json(http.MethodPut, "/api/auth/pin-code", `{"password":"`+rigPassword+`","newPinCode":"654321"}`),
		http.StatusBadRequest, "SAND Vault does not keep")
	wantStatus(t, "an unlock with the password",
		r.json(http.MethodPost, "/api/auth/session/unlock", `{"password":"`+rigPassword+`"}`),
		http.StatusBadRequest, "SAND Vault does not keep")
	wantStatus(t, "a change to a PIN that is not one",
		r.json(http.MethodPut, "/api/auth/pin-code", `{"pinCode":"123456","newPinCode":"abc"}`),
		http.StatusBadRequest, "six digits")
	if w := r.json(http.MethodPut, "/api/auth/pin-code", `{"pinCode":"123456","newPinCode":"654321"}`); w.Code != http.StatusNoContent {
		t.Fatalf("changing the PIN: %d %s", w.Code, w.Body.String())
	}
	wantStatus(t, "the old PIN", r.unlock("123456"), http.StatusBadRequest, "Wrong PIN code")

	wantStatus(t, "removing it with the wrong PIN",
		r.json(http.MethodDelete, "/api/auth/pin-code", `{"pinCode":"123456"}`), http.StatusBadRequest, "Wrong PIN code")
	if w := r.json(http.MethodDelete, "/api/auth/pin-code", `{"pinCode":"654321"}`); w.Code != http.StatusNoContent {
		t.Fatalf("removing the PIN: %d %s", w.Code, w.Body.String())
	}
	if got := r.status(); got.PIN {
		t.Fatalf("after removing the PIN: %+v", got)
	}
}

func TestUnlockingIsOneSessionsOwn(t *testing.T) {
	r := newRig(t)
	r.lib.pin = "123456"
	lake := r.lib.add("lake.jpg", dec19, "lake")
	diary := r.lib.add("diary.jpg", dec18, "diary")
	r.lib.assets[diary] = func(a Asset) Asset { a.Locked = true; return a }(r.lib.assets[diary])
	other := r.as(t)

	// Locked, the folder is not listed and its picture is not there by ID.
	closed := func(who string, c *rig) {
		t.Helper()
		wantStatus(t, who+": the locked months", c.do(http.MethodGet, "/api/timeline/buckets?visibility=locked", nil),
			http.StatusUnauthorized, "Elevated permission is required")
		wantStatus(t, who+": the locked month", c.do(http.MethodGet, "/api/timeline/bucket?visibility=locked&timeBucket=2026-12-01", nil),
			http.StatusUnauthorized, "Elevated permission is required")
		for _, path := range []string{"", "/thumbnail", "/original"} {
			wantStatus(t, who+": the locked picture"+path, c.do(http.MethodGet, "/api/assets/"+diary+path, nil),
				http.StatusBadRequest, "Not found or no access")
		}
		if got := c.status(); got.IsElevated || got.Expires != "" {
			t.Errorf("%s: %+v", who, got)
		}
	}
	closed("before unlocking", r)
	// The timeline is the rest, whoever asks.
	month := decode[bucketDTO](t, r.do(http.MethodGet, "/api/timeline/bucket?timeBucket=2026-12-01", nil), http.StatusOK)
	if len(month.ID) != 1 || month.ID[0] != lake || month.Visibility[0] != "timeline" {
		t.Fatalf("the timeline: %+v", month.ID)
	}

	wantStatus(t, "a wrong PIN", r.unlock("000000"), http.StatusBadRequest, "Wrong PIN code")
	closed("after a wrong PIN", r)
	if w := r.unlock("123456"); w.Code != http.StatusNoContent {
		t.Fatalf("unlocking: %d %s", w.Code, w.Body.String())
	}
	if got := r.status(); !got.IsElevated || got.Expires != "2026-12-31T12:15:00.000Z" {
		t.Errorf("unlocked: %+v", got)
	}
	months := decode[[]bucketCountDTO](t, r.do(http.MethodGet, "/api/timeline/buckets?visibility=locked", nil), http.StatusOK)
	if len(months) != 1 || months[0].Count != 1 {
		t.Errorf("the locked months: %+v", months)
	}
	month = decode[bucketDTO](t, r.do(http.MethodGet, "/api/timeline/bucket?visibility=locked&timeBucket=2026-12-01", nil), http.StatusOK)
	if len(month.ID) != 1 || month.ID[0] != diary || month.Visibility[0] != "locked" {
		t.Errorf("the locked month: %+v %v", month.ID, month.Visibility)
	}
	if got := decode[assetDTO](t, r.do(http.MethodGet, "/api/assets/"+diary, nil), http.StatusOK); got.Visibility != "locked" {
		t.Errorf("the locked picture is said to be on the %s", got.Visibility)
	}
	if w := r.do(http.MethodGet, "/api/assets/"+diary+"/original", nil); w.Code != http.StatusOK || w.Body.String() != "diary" {
		t.Errorf("the locked picture's bytes: %d %q", w.Code, w.Body.String())
	}
	// The count of the library is of the timeline.
	if got := decode[map[string]int](t, r.do(http.MethodGet, "/api/assets/statistics", nil), http.StatusOK); got["total"] != 1 {
		t.Errorf("statistics: %v", got)
	}

	// None of which another session has been given.
	closed("another session", other)

	if w := r.json(http.MethodPost, "/api/auth/session/lock", ``); w.Code != http.StatusNoContent {
		t.Fatalf("locking: %d %s", w.Code, w.Body.String())
	}
	closed("after locking", r)
}

func TestPicturesAreMovedIntoTheLockedFolderAndOut(t *testing.T) {
	r := newRig(t)
	r.lib.pin = "123456"
	lake := r.lib.add("lake.jpg", dec19, "lake")
	dog := r.lib.add("dog.jpg", dec18, "dog")
	move := `{"ids":["` + lake + `"],"visibility":"locked"}`

	wantStatus(t, "a move before unlocking", r.json(http.MethodPut, "/api/assets", move),
		http.StatusUnauthorized, "Elevated permission is required")
	r.unlock("123456")
	for name, w := range map[string]*httptest.ResponseRecorder{
		"an archive":            r.json(http.MethodPut, "/api/assets", `{"ids":["`+lake+`"],"visibility":"archive"}`),
		"a favourite beside it": r.json(http.MethodPatch, "/api/assets", `{"ids":["`+lake+`"],"visibility":"locked","isFavorite":true}`),
		"a rating on one":       r.json(http.MethodPut, "/api/assets/"+lake, `{"rating":5}`),
	} {
		wantStatus(t, name, w, http.StatusBadRequest, "SAND Vault does not keep")
	}
	wantStatus(t, "an update of nothing", r.json(http.MethodPut, "/api/assets", `{"ids":["`+lake+`"]}`), http.StatusBadRequest, "nothing to update")
	wantStatus(t, "an update of nobody", r.json(http.MethodPut, "/api/assets", `{"ids":[],"visibility":"locked"}`), http.StatusBadRequest, "at least one")
	if r.lib.assets[lake].Locked {
		t.Fatal("a refused update locked the picture")
	}

	// Either verb, as Immich's clients have used both; fields sent as null
	// are fields not sent.
	if w := r.json(http.MethodPut, "/api/assets", `{"ids":["`+lake+`"],"visibility":"locked","isFavorite":null}`); w.Code != http.StatusNoContent {
		t.Fatalf("a move by PUT: %d %s", w.Code, w.Body.String())
	}
	got := decode[assetDTO](t, r.json(http.MethodPatch, "/api/assets/"+dog, `{"visibility":"locked"}`), http.StatusOK)
	if got.ID != dog || got.Visibility != "locked" {
		t.Errorf("a move of one: %+v", got)
	}
	if !r.lib.assets[lake].Locked || !r.lib.assets[dog].Locked {
		t.Fatal("the pictures were not locked")
	}
	if w := r.json(http.MethodPatch, "/api/assets", `{"ids":["`+lake+`"],"visibility":"timeline"}`); w.Code != http.StatusNoContent {
		t.Fatalf("a move back: %d %s", w.Code, w.Body.String())
	}
	if r.lib.assets[lake].Locked {
		t.Error("the picture is still locked")
	}
	// A PIN is not taken away from under what it locks.
	wantStatus(t, "removing the PIN with a picture locked",
		r.json(http.MethodDelete, "/api/auth/pin-code", `{"pinCode":"123456"}`), http.StatusBadRequest, "still locked")
}

func TestAPhoneKeepsLockedPicturesNamesAndIsToldWhenOneMoves(t *testing.T) {
	r := newRig(t)
	r.lib.pin = "123456"
	lake := r.lib.add("lake.jpg", dec19, "lake")
	album := decode[albumDTO](t, r.json(http.MethodPost, "/api/albums", `{"albumName":"Tahoe","assetIds":["`+lake+`"]}`), http.StatusCreated)

	p := newPhone(t, r)
	p.sync()
	if got := p.assets[lake].Visibility; got != "timeline" {
		t.Fatalf("synced as %q", got)
	}
	r.unlock("123456")
	if w := r.json(http.MethodPut, "/api/assets", `{"ids":["`+lake+`"],"visibility":"locked"}`); w.Code != http.StatusNoContent {
		t.Fatalf("the move: %d %s", w.Code, w.Body.String())
	}
	r.json(http.MethodPost, "/api/auth/session/lock", ``)

	// The phone's own locked folder is drawn from its copy, so the picture
	// stays in the feed, moved, though this session is locked again.
	p.sync()
	if got := p.assets[lake].Visibility; got != "locked" || p.lines["AssetV2"] != 1 {
		t.Errorf("after the move: synced as %q in %d lines", got, p.lines["AssetV2"])
	}
	// The folder views are of the timeline.
	if got := decode[[]string](t, r.do(http.MethodGet, "/api/view/folder/unique-paths", nil), http.StatusOK); len(got) != 0 {
		t.Errorf("folders: %v", got)
	}
	if got := decode[[]assetDTO](t, r.do(http.MethodGet, "/api/view/folder?path=/Photos", nil), http.StatusOK); len(got) != 0 {
		t.Errorf("the folder holds %d", len(got))
	}
	// And so is the album.
	if got := decode[[]bucketCountDTO](t, r.do(http.MethodGet, "/api/timeline/buckets?albumId="+album.ID, nil), http.StatusOK); len(got) != 0 {
		t.Errorf("the album's months: %+v", got)
	}
}

func TestALibraryIsToldWhichSessionAsks(t *testing.T) {
	if got := SessionOf(context.Background()); got != "" {
		t.Errorf("a context that names no session: %q", got)
	}
	if got := SessionOf(WithSession(context.Background(), "token-9")); got != "token-9" {
		t.Errorf("SessionOf: %q", got)
	}
}
