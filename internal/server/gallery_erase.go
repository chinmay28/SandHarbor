package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Deleting pictures from the gallery, one or a screenful, as one run.
//
// DELETE /api/gallery/files/{id} erases one picture per request: a read of
// the library, a round of erasures, the whole index written, and only then an
// answer. A selection deleted that way is all of that once per picture, one
// after another, behind a button with nothing to say about it. This is the
// same act handed to the machine instead (see erase_runs.go): the pictures go
// a few abreast in one index write, the answer is the run, and the page
// follows it — or does not — through GET /api/delete/runs, and stops it with
// DELETE /api/delete/runs/{run}.

// galleryDeleteRequest names the pictures to erase, by file ID.
type galleryDeleteRequest struct {
	IDs []string `json:"ids"`
}

// previewSweepTimeout is how long the previews of deleted pictures are given
// to follow them out.
const previewSweepTimeout = 5 * time.Minute

// previewOf pairs a picture with the preview the gallery kept of it.
type previewOf struct {
	file, preview string
}

// previewsOf finds the stored previews of the files named, reading only the
// index. Files with none are left out.
func previewsOf(v *vault.Vault, scope vault.Scope, home string, ids []string) []previewOf {
	var pairs []previewOf
	for _, id := range ids {
		if e := previewEntry(v, scope, home, id); e != nil {
			pairs = append(pairs, previewOf{file: id, preview: e.ID})
		}
	}
	return pairs
}

// sweepPreviews erases the previews whose pictures have left the index, and
// leaves the rest: a delete stopped part-way keeps the previews of what it
// did not reach. One that will not go is left behind rather than reported —
// the delete it follows has already happened.
func sweepPreviews(ctx context.Context, v *vault.Vault, pairs []previewOf) {
	var doomed []string
	for _, p := range pairs {
		if _, err := v.Entry(p.file); err != nil {
			doomed = append(doomed, p.preview)
		}
	}
	if len(doomed) > 0 {
		v.DeleteMany(ctx, doomed, nil)
	}
}

// handleGalleryDelete erases pictures from the vault, and the previews the
// gallery kept of them, as one detached run. It answers 202 with the run, or
// 200 with nothing deleted when none of the pictures named is there any more
// — a selection deleted twice, which is not an error. Everything before the
// answer is read off the index: nothing is asked of an account until the run
// has been handed back.
func (s *Server) handleGalleryDelete(w http.ResponseWriter, r *http.Request) {
	var req galleryDeleteRequest
	if err := decodeJSONLimit(r, &req, maxEraseBody); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	targets := make([]relocateTarget, 0, len(req.IDs))
	for _, id := range req.IDs {
		if id = strings.TrimSpace(id); id != "" {
			targets = append(targets, relocateTarget{ID: id})
		}
	}
	if len(targets) == 0 {
		writeError(w, http.StatusBadRequest, "name the pictures to delete", "BAD_REQUEST")
		return
	}

	v, _ := s.Vault()
	plan, err := planErase(v, targets)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	if len(plan.ids) == 0 {
		writeJSON(w, http.StatusOK, eraseAnswer("deleted", &eraseReport{Missing: plan.missing, Warnings: []string{}}))
		return
	}

	// The previews are found now, while the request is here to say which
	// gallery it is for. A gallery that cannot be found costs the previews
	// their sweep, not the pictures their delete.
	sweepPreviewsAfter(v, requestScope(r), plan)

	s.startDetachedErase(w, v, eraseLabel(v, targets), plan)
}

// sweepPreviewsAfter has a delete take the gallery's previews of its
// pictures with it, whichever page asked for the delete. It works off the
// index alone. Where the gallery lives is all that is wanted of its Library,
// and reading the Library itself is a fetch from the accounts whenever it is
// not in memory: seconds, on a slow one, between a tap on Delete and anything
// to show for it.
func sweepPreviewsAfter(v *vault.Vault, scope vault.Scope, plan *erasePlan) {
	library, home, err := findLibrary(v, scope)
	if err != nil || library == nil {
		return
	}
	pairs := previewsOf(v, scope, home, plan.ids)
	if len(pairs) == 0 {
		return
	}
	plan.after = func() {
		// On a context of its own: a run that was stopped still owes the
		// pictures it did erase their previews.
		ctx, cancel := context.WithTimeout(context.Background(), previewSweepTimeout)
		defer cancel()
		sweepPreviews(ctx, v, pairs)
	}
}
