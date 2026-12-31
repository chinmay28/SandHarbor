package server

import (
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/chinmay28/SandHarbor/internal/autolock"
	"github.com/chinmay28/SandHarbor/internal/vault"
)

// How long the vault may sit unused before it locks itself.
//
// The server is started with one answer (--idle-timeout, thirty minutes if
// nothing is said). The settings page can give another, from a minute to a
// day, kept in autolock.json beside the vault (internal/autolock). A choice
// made on the page wins over the flag and takes effect at once; removing it
// goes back to the flag.
//
// Immich's apps are the exception. A session opened through Immich's API
// keeps the timeout the server was started with, whatever the page says
// (immichSessions.Login), so a server set up for a phone that backs up in the
// background is not signed out of by a change made here. The vault stays
// unlocked for as long as such a session is live, as it always did. This file reads the choice when the vault is opened,
// answers the page, and tells the session store when the answer changes.

// autoLockState is the choice in effect and where it is kept.
type autoLockState struct {
	mu     sync.Mutex
	path   string
	chosen time.Duration // zero: nothing chosen, the server's own applies
}

// loadAutoLock reads the choice beside the vault. Called once, when the vault
// is opened.
//
// A file that cannot be used — a hand edit past a day, say — is reported and
// the server's own timeout applies, since that is the one the operator gave
// and a server that will not start over a settings file is the worse failure.
func (s *Server) loadAutoLock(v *vault.Vault) {
	path := autolock.PathFor(v.Path())
	config, err := autolock.Load(path)
	if err != nil {
		log.Printf("auto-lock: %v; using the server's timeout", err)
		config = autolock.Config{}
	}
	chosen, _ := config.IdleTimeout()
	s.autoLock = &autoLockState{path: path, chosen: chosen}
}

// serverIdleTimeout is the timeout the server was started with.
func (s *Server) serverIdleTimeout() time.Duration {
	if s.IdleTimeout > 0 {
		return s.IdleTimeout
	}
	return DefaultIdleTimeout
}

// idleTimeout is the timeout in effect: the one chosen on the settings page,
// or else the one the server was started with.
func (s *Server) idleTimeout() time.Duration {
	if a := s.autoLock; a != nil {
		a.mu.Lock()
		chosen := a.chosen
		a.mu.Unlock()
		if chosen > 0 {
			return chosen
		}
	}
	return s.serverIdleTimeout()
}

// autoLockView is what the settings page is drawn from. Everything is in
// seconds, and the range comes with it so the page knows no limit the server
// does not tell it.
type autoLockView struct {
	// IdleTimeoutSeconds is the timeout in effect.
	IdleTimeoutSeconds int64 `json:"idle_timeout_seconds"`
	// Custom is true when that came from the settings page rather than
	// from how the server was started.
	Custom bool `json:"custom"`
	// ServerSeconds is what the server was started with, which is what
	// removing the choice goes back to. It may be longer than MaxSeconds.
	ServerSeconds int64 `json:"server_seconds"`
	MinSeconds    int64 `json:"min_seconds"`
	MaxSeconds    int64 `json:"max_seconds"`
	// ImmichSeconds is the timeout Immich's apps are held to — the
	// server's, always — and is present only when Immich's API is served.
	// The page says so, since a vault one of them is signed in to stays
	// open past the timeout chosen here.
	ImmichSeconds int64 `json:"immich_seconds,omitempty"`
}

// autoLockViewLocked is called with the state's lock held.
func (s *Server) autoLockViewLocked(a *autoLockState) autoLockView {
	effective := a.chosen
	if effective <= 0 {
		effective = s.serverIdleTimeout()
	}
	var immichSeconds int64
	if s.ImmichPort > 0 {
		immichSeconds = int64(s.serverIdleTimeout() / time.Second)
	}
	return autoLockView{
		ImmichSeconds:      immichSeconds,
		IdleTimeoutSeconds: int64(effective / time.Second),
		Custom:             a.chosen > 0,
		ServerSeconds:      int64(s.serverIdleTimeout() / time.Second),
		MinSeconds:         int64(autolock.Min / time.Second),
		MaxSeconds:         int64(autolock.Max / time.Second),
	}
}

// handleAutoLockGet answers GET /api/autolock.
func (s *Server) handleAutoLockGet(w http.ResponseWriter, r *http.Request) {
	a := s.autoLock
	a.mu.Lock()
	view := s.autoLockViewLocked(a)
	a.mu.Unlock()
	writeJSON(w, http.StatusOK, view)
}

// autoLockRequest is the body of PUT /api/autolock.
type autoLockRequest struct {
	IdleTimeoutSeconds int64 `json:"idle_timeout_seconds"`
}

// handleAutoLockPut answers PUT /api/autolock: choose a timeout from a minute
// to a day, save it, apply it to every live session, and answer as GET does.
func (s *Server) handleAutoLockPut(w http.ResponseWriter, r *http.Request) {
	var req autoLockRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	config := autolock.Config{IdleTimeoutSeconds: req.IdleTimeoutSeconds}
	// Zero is "nothing chosen" to the file, and that is DELETE's to say.
	if req.IdleTimeoutSeconds == 0 {
		writeError(w, http.StatusBadRequest, (&autolock.RangeError{}).Error(), "OUT_OF_RANGE")
		return
	}
	if err := config.Validate(); err != nil {
		code := "BAD_REQUEST"
		var rangeErr *autolock.RangeError
		if errors.As(err, &rangeErr) {
			code = "OUT_OF_RANGE"
		}
		writeError(w, http.StatusBadRequest, err.Error(), code)
		return
	}
	s.setAutoLock(w, config)
}

// handleAutoLockReset answers DELETE /api/autolock: back to the timeout the
// server was started with.
func (s *Server) handleAutoLockReset(w http.ResponseWriter, r *http.Request) {
	s.setAutoLock(w, autolock.Config{})
}

// setAutoLock saves a validated choice, applies it, and answers with the
// view. Saved before it is applied, so a timeout that could not be written
// down is not one the server runs until its next restart and then forgets.
func (s *Server) setAutoLock(w http.ResponseWriter, config autolock.Config) {
	a := s.autoLock
	a.mu.Lock()
	defer a.mu.Unlock()

	if err := autolock.Save(a.path, config); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "SAVE_FAILED")
		return
	}
	a.chosen, _ = config.IdleTimeout()
	view := s.autoLockViewLocked(a)
	s.sessions.setIdleTimeout(time.Duration(view.IdleTimeoutSeconds) * time.Second)
	log.Printf("auto-lock: the vault now locks after %s unused", time.Duration(view.IdleTimeoutSeconds)*time.Second)
	writeJSON(w, http.StatusOK, view)
}
