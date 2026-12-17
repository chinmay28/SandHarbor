package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Flattening a folder, as a job the server runs — the same shape, and for the
// same reasons, as filing one by date (date_file_run.go): the plan is made and
// carried out by vault.RunFlatten, and the page that asked is free to go.
//
// One at a time, and not beside a filing by date either: both rearrange a
// tree, and two plans taken from the same tree a moment apart would refuse
// each other's moves. A second ask for the same flatten joins the run going;
// any other is refused with 409 until it is done. Locking the vault ends it:
// what it moved is moved, and flattening again picks up exactly what is left.

// flattenWatch holds the run that is going, or the last one that ran.
type flattenWatch = jobWatch[vault.FlattenRun, vault.FlattenRun]

func newFlattenWatch() *flattenWatch {
	return newJobWatch[vault.FlattenRun, vault.FlattenRun]()
}

// flattenRequest is what a run is asked for: the plan's own questions (see
// handleFolderFlatten), and whether to clear up after it.
type flattenRequest struct {
	Path   string `json:"path"`
	Keep   int    `json:"keep"`
	From   string `json:"from"`
	Merge  bool   `json:"merge"`
	Prefix bool   `json:"prefix"`
	Prune  bool   `json:"prune"`
}

// flattenScope names a flatten: two asks are the same run only if every answer
// they would give is the same.
func flattenScope(scope vault.Scope, dir string, opts vault.FlattenRunOptions) string {
	return fmt.Sprintf("%s:%s:keep=%d:from=%s:merge=%t:prefix=%t:prune=%t",
		scope, dir, opts.Keep, opts.From, opts.Merge, opts.Prefix, opts.Prune)
}

// handleFlattenStart starts flattening {path} (and ?vault=), or joins the run
// already going for the same flatten. 202 when it started one, 200 when it
// joined one, 409 when a different flatten or a filing by date is running.
func (s *Server) handleFlattenStart(w http.ResponseWriter, r *http.Request) {
	var req flattenRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	scope := requestScope(r)
	dir := vault.CleanDir(req.Path)
	opts := vault.FlattenRunOptions{
		FlattenOptions: vault.FlattenOptions{
			Keep:   req.Keep,
			From:   vault.FlattenEnd(req.From),
			Merge:  req.Merge,
			Prefix: req.Prefix,
		},
		Prune: req.Prune,
	}
	// Said out loud, so that asking from the top and asking with no end at all
	// are the same flatten to join rather than two that refuse each other.
	if opts.From == "" {
		opts.From = vault.FromTop
	}
	// Refused now rather than as a run that fails a moment later.
	if _, err := v.Flatten(scope, dir, opts.FlattenOptions); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	if s.dateFiles.running() || s.prunes.running() {
		organizeBusy(w)
		return
	}

	status, outcome := s.flattens.start(flattenScope(scope, dir, opts),
		func(ctx context.Context, onProgress func(vault.FlattenRun)) (*vault.FlattenRun, error) {
			run, err := v.RunFlatten(ctx, scope, dir, opts, func(at vault.FlattenRun) {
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

// handleFlattenStatus answers with the run going, or the last one that ran.
func (s *Server) handleFlattenStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.flattens.status())
}

// handleFlattenStop ends the run after the batch in hand. What it moved stays
// moved, and its counts stand as its result, marked as stopped.
func (s *Server) handleFlattenStop(w http.ResponseWriter, r *http.Request) {
	s.flattens.cancel()
	writeJSON(w, http.StatusOK, s.flattens.status())
}

// organizeBusy refuses a run because one of the organizer's jobs is already
// rearranging a tree. The check before a start and the start itself are not
// one step, so two asks at the same moment could both pass it — which costs
// nothing worse than moves each run refuses and names, never a lost file.
func organizeBusy(w http.ResponseWriter) {
	writeError(w, http.StatusConflict,
		"another folder is already being organized — wait for that to finish", "ORGANIZE_BUSY")
}
