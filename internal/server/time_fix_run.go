package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Fixing a folder's timestamps, as a job the server runs: vault.RunTimeFix
// plans and carries it out, opening the photographs and videos whose names say
// nothing, and the page that asked is free to go. A camera roll is hours of
// reading, and none of it needs a dialog held open.
//
// One at a time, and not beside a filing by date: a filing plans from the
// very dates this is changing, so the two together would file by a mixture of
// the dates before and after. Flattening and removing empty folders read no
// dates, and go ahead beside it. A second ask for the same fix joins the run
// going; any other is refused with 409 until it is done. Locking the vault
// ends it, and what it had read is written first.

// timeFixWatch holds the run that is going, or the last one that ran.
type timeFixWatch = jobWatch[vault.TimeFixRun, vault.TimeFixRun]

func newTimeFixWatch() *timeFixWatch {
	return newJobWatch[vault.TimeFixRun, vault.TimeFixRun]()
}

// timeFixRequest is what a run is asked for: the plan's own questions (see
// handleFolderTimestamps), and whether to open the files whose names say
// nothing.
type timeFixRequest struct {
	Path   string `json:"path"`
	Deep   bool   `json:"deep"`
	Read   bool   `json:"read"`
	Offset int    `json:"offset"`
}

// timeFixScope names a fix: two asks are the same run only if every answer
// they would give is the same.
func timeFixScope(scope vault.Scope, dir string, opts vault.TimeFixRunOptions) string {
	return fmt.Sprintf("%s:%s:deep=%t:read=%t:offset=%d", scope, dir, opts.Deep, opts.Read, opts.Offset)
}

// handleTimeFixStart starts fixing the timestamps under {path} (and ?vault=),
// or joins the run already going for the same fix. 202 when it started one,
// 200 when it joined one, 409 when a different fix or a filing by date is
// running.
func (s *Server) handleTimeFixStart(w http.ResponseWriter, r *http.Request) {
	var req timeFixRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	scope := requestScope(r)
	dir := vault.CleanDir(req.Path)
	opts := vault.TimeFixRunOptions{
		TimeFixOptions: vault.TimeFixOptions{Deep: req.Deep, Offset: req.Offset},
		Read:           req.Read,
	}
	// Refused now rather than as a run that fails a moment later.
	if _, err := v.TimeFixes(scope, dir, opts.TimeFixOptions); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	if s.dateFiles.running() {
		organizeBusy(w)
		return
	}

	status, outcome := s.timeFixes.start(timeFixScope(scope, dir, opts),
		func(ctx context.Context, onProgress func(vault.TimeFixRun)) (*vault.TimeFixRun, error) {
			run, err := v.RunTimeFix(ctx, scope, dir, opts, func(at vault.TimeFixRun) {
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

// handleTimeFixStatus answers with the run going, or the last one that ran.
func (s *Server) handleTimeFixStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.timeFixes.status())
}

// handleTimeFixStop ends the run after the files being opened. What it read
// is written, and its counts stand as its result, marked as stopped.
func (s *Server) handleTimeFixStop(w http.ResponseWriter, r *http.Request) {
	s.timeFixes.cancel()
	writeJSON(w, http.StatusOK, s.timeFixes.status())
}
