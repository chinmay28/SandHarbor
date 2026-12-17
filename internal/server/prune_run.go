package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Removing the empty folders under one, as a job the server runs — the third
// of the organizer's tree-wide jobs, beside filing by date (date_file_run.go)
// and flattening (flatten_run.go), and shaped as they are: vault.RunPrune
// finds the folders and removes them in one write, and the page that asked is
// free to go.
//
// Not beside either of the others: a flatten or a filing makes its folders
// before it moves anything into them, and a prune between the two would take
// them away. So one of the three at a time; a second ask for the same folder
// joins the run going, and any other is refused with 409 until it is done.
// Locking the vault ends it.

// pruneWatch holds the run that is going, or the last one that ran.
type pruneWatch = jobWatch[vault.OrganizeRun, vault.OrganizeRun]

func newPruneWatch() *pruneWatch {
	return newJobWatch[vault.OrganizeRun, vault.OrganizeRun]()
}

// pruneRequest is what a run is asked for: the folder to tidy.
type pruneRequest struct {
	Path string `json:"path"`
}

func pruneScope(scope vault.Scope, dir string) string {
	return fmt.Sprintf("%s:%s", scope, dir)
}

// handlePruneStart starts removing the empty folders under {path} (and
// ?vault=), or joins the run already going for the same folder. 202 when it
// started one, 200 when it joined one, 409 when another of the organizer's
// runs is going.
func (s *Server) handlePruneStart(w http.ResponseWriter, r *http.Request) {
	var req pruneRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	scope := requestScope(r)
	dir := vault.CleanDir(req.Path)
	// Refused now — no such folder, a locked vault — rather than as a run
	// that fails a moment later.
	if _, err := v.Survey(scope, dir); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	if s.dateFiles.running() || s.flattens.running() {
		organizeBusy(w)
		return
	}

	status, outcome := s.prunes.start(pruneScope(scope, dir),
		func(ctx context.Context, onProgress func(vault.OrganizeRun)) (*vault.OrganizeRun, error) {
			run, err := v.RunPrune(ctx, scope, dir, func(at vault.OrganizeRun) {
				onProgress(at)
				s.noteExternalActivity()
			})
			if err != nil {
				return nil, err
			}
			return &run, nil
		}, organizeTimeout)

	switch outcome {
	case jobStarted:
		writeJSON(w, http.StatusAccepted, status)
	case jobJoined:
		writeJSON(w, http.StatusOK, status)
	default:
		organizeBusy(w)
	}
}

// handlePruneStatus answers with the run going, or the last one that ran.
func (s *Server) handlePruneStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.prunes.status())
}

// handlePruneStop ends the run if its write has not begun; once it has, the
// write is finished and the folders it removed stay removed.
func (s *Server) handlePruneStop(w http.ResponseWriter, r *http.Request) {
	s.prunes.cancel()
	writeJSON(w, http.StatusOK, s.prunes.status())
}
