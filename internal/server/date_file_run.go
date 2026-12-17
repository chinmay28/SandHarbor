package server

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Filing a folder by date, as a job the server runs — the shape of every other
// long job here (job_watch.go).
//
// It was the browser's to run, a batch to a request, and for a folder of a few
// hundred files that was over before anybody could mind. A camera roll of a
// hundred thousand is hundreds of index writes, and a run that lives in a
// dialog is a dialog that cannot be closed and a phone that must stay awake
// for all of them. Here the page asks once and is free to go: the plan is made
// and carried out by vault.FileByDate, and the strip over the file list says
// where it has got to, on this page or the next one opened.
//
// One at a time, and not beside a flatten either (see flatten_run.go). A
// second ask for the same filing joins the run going; any other is refused
// with 409 until it is done. Locking the vault ends it, like
// every job that writes the index: what it filed is filed, and filing again
// picks up exactly what is left.

// organizeTimeout bounds a run of either of the organizer's jobs. It is twenty
// index writes and a pack of pictures per folder, so even a very large one is
// minutes; a day is a run that has hung.
const organizeTimeout = 24 * time.Hour

// dateFileWatch holds the run that is going, or the last one that ran.
type dateFileWatch = jobWatch[vault.DateFiling, vault.DateFiling]

func newDateFileWatch() *dateFileWatch {
	return newJobWatch[vault.DateFiling, vault.DateFiling]()
}

// dateFileRequest is what a run is asked for: the plan's own questions (see
// handleFolderDateSort), and whether to clear up after it.
type dateFileRequest struct {
	Path   string `json:"path"`
	Grain  string `json:"grain"`
	Deep   bool   `json:"deep"`
	Offset int    `json:"offset"`
	Prune  bool   `json:"prune"`
}

// dateFileScope names a filing: two asks are the same run only if every answer
// they would give is the same.
func dateFileScope(scope vault.Scope, dir string, opts vault.DateFileOptions) string {
	return fmt.Sprintf("%s:%s:%s:deep=%t:prune=%t:offset=%d",
		scope, dir, opts.Grain, opts.Deep, opts.Prune, opts.Offset)
}

// handleDateFileStart starts filing {path} (and ?vault=) by date, or joins the
// run already going for the same filing. 202 when it started one, 200 when it
// joined one, 409 when a different filing is running (GET says which).
func (s *Server) handleDateFileStart(w http.ResponseWriter, r *http.Request) {
	var req dateFileRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	scope := requestScope(r)
	dir := vault.CleanDir(req.Path)
	opts := vault.DateFileOptions{
		DateSortOptions: vault.DateSortOptions{
			Grain:  vault.DateGrain(req.Grain),
			Deep:   req.Deep,
			Offset: req.Offset,
		},
		Prune: req.Prune,
	}
	// Said out loud, so that asking by month and asking with no grain at all
	// are the same filing to join rather than two that refuse each other.
	if opts.Grain == "" {
		opts.Grain = vault.ByMonth
	}
	// Refused now rather than as a run that fails a moment later. It is the
	// plan itself that is asked for, since only the plan knows what it will
	// not take — and it is a walk of an index already open.
	if _, err := v.DateSort(scope, dir, opts.DateSortOptions); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	if s.flattens.running() || s.prunes.running() || s.timeFixes.running() {
		organizeBusy(w)
		return
	}

	status, outcome := s.dateFiles.start(dateFileScope(scope, dir, opts),
		func(ctx context.Context, onProgress func(vault.DateFiling)) (*vault.DateFiling, error) {
			run, err := v.FileByDate(ctx, scope, dir, opts, func(at vault.DateFiling) {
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

// handleDateFileStatus answers with the run going, or the last one that ran.
func (s *Server) handleDateFileStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.dateFiles.status())
}

// handleDateFileStop ends the run after the batch in hand. What it filed stays
// filed, and its counts stand as its result, marked as stopped.
func (s *Server) handleDateFileStop(w http.ResponseWriter, r *http.Request) {
	s.dateFiles.cancel()
	writeJSON(w, http.StatusOK, s.dateFiles.status())
}
