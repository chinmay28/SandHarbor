package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Restricted files: a password of their own, opening and closing them, and
// marking files and folders. What a restricted file is, and what the gate
// refuses, is the vault's (restrict.go); this is the HTTP shape of it.

type restrictedPasswordRequest struct {
	// Current is the password being replaced; empty when setting the first.
	Current  string `json:"current,omitempty"`
	Password string `json:"password"`
}

type restrictedOpenRequest struct {
	Password string `json:"password"`
	// Minutes is how long restricted files stay open with none of them read.
	// Zero is the vault's default.
	Minutes int `json:"minutes,omitempty"`
}

type restrictedMarkRequest struct {
	Path       string `json:"path"`
	Vault      string `json:"vault,omitempty"`
	Restricted bool   `json:"restricted"`
}

// handleRestrictedStatus says whether a password is set and whether restricted
// files are open. Polled by the page to show the countdown, so it does not
// count as using them.
func (s *Server) handleRestrictedStatus(w http.ResponseWriter, r *http.Request) {
	v, _ := s.Vault()
	status, err := v.RestrictionStatus()
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// handleRestrictedPassword sets the password, or changes it given the current
// one.
func (s *Server) handleRestrictedPassword(w http.ResponseWriter, r *http.Request) {
	var req restrictedPasswordRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	if err := v.SetRestrictionPassword(req.Current, req.Password); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	s.writeRestrictedStatus(w, v)
}

// handleRestrictedPasswordRemove takes the password away, given it, once
// nothing is marked.
func (s *Server) handleRestrictedPasswordRemove(w http.ResponseWriter, r *http.Request) {
	var req restrictedPasswordRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	if err := v.RemoveRestrictionPassword(req.Password); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	s.writeRestrictedStatus(w, v)
}

// handleRestrictedOpen opens restricted files with their password.
func (s *Server) handleRestrictedOpen(w http.ResponseWriter, r *http.Request) {
	var req restrictedOpenRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	if req.Minutes < 0 {
		writeError(w, http.StatusBadRequest, "minutes must not be negative", "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	status, err := v.OpenRestricted(req.Password, time.Duration(req.Minutes)*time.Minute)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// handleRestrictedClose closes restricted files now. Stream links already
// handed out are left: each read under one asks the gate again, and is
// refused from here on.
func (s *Server) handleRestrictedClose(w http.ResponseWriter, r *http.Request) {
	v, _ := s.Vault()
	v.CloseRestricted()
	s.writeRestrictedStatus(w, v)
}

// handleRestrictedMark marks a file or folder restricted, or unmarks it.
func (s *Server) handleRestrictedMark(w http.ResponseWriter, r *http.Request) {
	var req restrictedMarkRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required", "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	mark, err := v.SetRestricted(vault.Scope(req.Vault), req.Path, req.Restricted)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	// A picture marked here has moved into Immich's locked folder, or out.
	s.tellImmich(vault.Scope(req.Vault))
	writeJSON(w, http.StatusOK, mark)
}

func (s *Server) writeRestrictedStatus(w http.ResponseWriter, v *vault.Vault) {
	status, err := v.RestrictionStatus()
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}
