package immich

import (
	"encoding/json"
	"net/http"
)

// The locked folder.
//
// Immich keeps a PIN of six digits for each user and lets a session that
// gives it see the user's locked assets for a quarter of an hour. Here the
// PIN, and what is locked, are the Library's (Locks); this is the HTTP shape
// of them. The session is always the one the request came under.

// validPIN reports whether a PIN is one Immich's clients can type: six
// digits.
func validPIN(pin string) bool {
	if len(pin) != 6 {
		return false
	}
	for _, c := range pin {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// pinRequest is the body of every request that carries a PIN. Immich also
// lets the account's password stand in for a forgotten PIN; a library has
// one way into its locked folder, and a request that offers the password is
// told so.
type pinRequest struct {
	PIN      string `json:"pinCode"`
	Password string `json:"password"`
	NewPIN   string `json:"newPinCode"`
}

// readPIN reads a request that must carry the current PIN.
func readPIN(w http.ResponseWriter, r *http.Request) (pinRequest, bool) {
	var req pinRequest
	if !readJSON(w, r, &req) {
		return req, false
	}
	switch {
	case req.PIN == "" && req.Password != "":
		fail(w, http.StatusBadRequest, "SAND Vault does not keep a way past the PIN: the locked folder opens with its PIN, not the password")
		return req, false
	case !validPIN(req.PIN):
		fail(w, http.StatusBadRequest, "pinCode must be six digits")
		return req, false
	}
	return req, true
}

// handleAuthStatus says what the session may do beyond being signed in:
// whether there is a PIN, and whether this session has given it.
func (a *api) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	state, err := a.Library.LockState(r.Context())
	if err != nil {
		libraryError(w, err)
		return
	}
	out := map[string]any{"pinCode": state.PIN, "password": true, "isElevated": state.Unlocked}
	if state.Unlocked {
		out["pinExpiresAt"] = stamp(state.Until)
	}
	writeJSON(w, http.StatusOK, out)
}

// handlePINSetup sets the first PIN.
func (a *api) handlePINSetup(w http.ResponseWriter, r *http.Request) {
	var req pinRequest
	if !readJSON(w, r, &req) {
		return
	}
	if !validPIN(req.PIN) {
		fail(w, http.StatusBadRequest, "pinCode must be six digits")
		return
	}
	state, err := a.Library.LockState(r.Context())
	if err != nil {
		libraryError(w, err)
		return
	}
	if state.PIN {
		fail(w, http.StatusBadRequest, "User already has a PIN code")
		return
	}
	a.pinDone(w, a.Library.SetPIN(r.Context(), "", req.PIN))
}

// handlePINChange replaces the PIN, given the current one.
func (a *api) handlePINChange(w http.ResponseWriter, r *http.Request) {
	req, ok := readPIN(w, r)
	if !ok {
		return
	}
	if !validPIN(req.NewPIN) {
		fail(w, http.StatusBadRequest, "newPinCode must be six digits")
		return
	}
	a.pinDone(w, a.Library.SetPIN(r.Context(), req.PIN, req.NewPIN))
}

// handlePINRemove takes the PIN away, given it.
func (a *api) handlePINRemove(w http.ResponseWriter, r *http.Request) {
	req, ok := readPIN(w, r)
	if !ok {
		return
	}
	a.pinDone(w, a.Library.RemovePIN(r.Context(), req.PIN))
}

// handleSessionUnlock opens the locked folder to this session.
func (a *api) handleSessionUnlock(w http.ResponseWriter, r *http.Request) {
	req, ok := readPIN(w, r)
	if !ok {
		return
	}
	_, err := a.Library.Unlock(r.Context(), req.PIN)
	a.pinDone(w, err)
}

// handleSessionLock closes it again, which Immich's app does on leaving the
// folder.
func (a *api) handleSessionLock(w http.ResponseWriter, r *http.Request) {
	a.pinDone(w, a.Library.Lock(r.Context()))
}

// pinDone answers a change to the PIN or to who has given it, which has
// nothing to say when it works.
func (a *api) pinDone(w http.ResponseWriter, err error) {
	if err != nil {
		libraryError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// noOtherUpdates is the refusal for an update to anything about a picture
// but which folder it is in.
const noOtherUpdates = "favourites, archives, descriptions, ratings or edited dates: a picture is stored as it is"

// readVisibility reads an update to assets, of which the only part a library
// can carry out is a move into the locked folder or out of it. locked says
// which. Anything else asked for refuses the whole update: half of one is
// not what was asked.
func readVisibility(w http.ResponseWriter, r *http.Request) (ids []string, locked, ok bool) {
	var req map[string]json.RawMessage
	if !readJSON(w, r, &req) {
		return nil, false, false
	}
	var visibility string
	for field, value := range req {
		switch {
		case string(value) == "null":
		case field == "ids":
			if json.Unmarshal(value, &ids) != nil {
				fail(w, http.StatusBadRequest, "ids must be a list of asset IDs")
				return nil, false, false
			}
		case field == "visibility":
			_ = json.Unmarshal(value, &visibility)
		default:
			unsupported(noOtherUpdates)(w, r)
			return nil, false, false
		}
	}
	switch visibility {
	case visibilityLocked:
		return ids, true, true
	case visibilityTimeline:
		return ids, false, true
	case "":
		fail(w, http.StatusBadRequest, "nothing to update")
	default:
		unsupported("an archive or hidden pictures: a picture is on the timeline or in the locked folder")(w, r)
	}
	return nil, false, false
}

// handleAssetsUpdate moves assets into the locked folder or out of it.
func (a *api) handleAssetsUpdate(w http.ResponseWriter, r *http.Request) {
	ids, locked, ok := readVisibility(w, r)
	if !ok {
		return
	}
	if len(ids) == 0 {
		fail(w, http.StatusBadRequest, "ids must name at least one asset")
		return
	}
	if err := a.Library.SetLocked(r.Context(), ids, locked); err != nil {
		libraryError(w, err)
		return
	}
	a.changed()
	w.WriteHeader(http.StatusNoContent)
}

// handleAssetUpdate is the same for one asset, answered with the asset as it
// now is.
func (a *api) handleAssetUpdate(w http.ResponseWriter, r *http.Request) {
	_, locked, ok := readVisibility(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if err := a.Library.SetLocked(r.Context(), []string{id}, locked); err != nil {
		libraryError(w, err)
		return
	}
	a.changed()
	asset, err := a.Library.Asset(r.Context(), id)
	if err != nil {
		libraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, assetOf(asset))
}
