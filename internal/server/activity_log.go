package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// The activity log, as the browser reads it, and the deletes written to it.
//
// The log itself is the vault's (vault/activity.go): what was done, how it
// came out, how long it took, and how long each account took to answer. This
// file is the two ends of it the server owns — turning a finished delete into
// an entry, and serving the entries a page at a time.

// activityPageSize is how many entries a page carries when the request does
// not say.
const activityPageSize = 25

// eraseActivity is the log entry for a delete that has ended. err is what the
// delete returned: nil for one that ran out, a context's error for one that
// was stopped, anything else for one that failed.
func eraseActivity(plan *erasePlan, report *eraseReport, err error, started time.Time, took time.Duration, accounts []vault.AccountTiming) vault.Activity {
	a := vault.Activity{
		Kind:      "delete",
		What:      plan.label,
		Outcome:   vault.ActivityDone,
		StartedAt: started,
		TookMS:    took.Milliseconds(),
		Of:        plan.total,
		Accounts:  accounts,
	}
	if plan.private {
		// The log opens with the main vault's password; a sub vault's files
		// are not to be named where that is all it takes to read them.
		a.What = "items in a sub vault"
	}
	if report != nil {
		a.Files, a.Folders = report.Deleted, report.Folders
		if !plan.private {
			a.Notes = report.Warnings
		} else {
			a.NotesLeftOut = len(report.Warnings)
		}
	}
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		a.Outcome = vault.ActivityStopped
	default:
		a.Outcome, a.Error = vault.ActivityFailed, err.Error()
	}
	return a
}

// logErase writes a finished delete to the log. A log that cannot be written
// is said once here and costs the delete nothing.
func logErase(v *vault.Vault, plan *erasePlan, report *eraseReport, err error, started time.Time, took time.Duration, accounts []vault.AccountTiming) {
	if logErr := v.RecordActivity(eraseActivity(plan, report, err, started, took, accounts)); logErr != nil {
		log.Printf("a delete was not written to the activity log: %v", logErr)
	}
}

// handleActivity answers with a page of the log, newest first: ?limit entries
// starting ?offset from the newest.
func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	offset, limit := 0, activityPageSize
	for name, into := range map[string]*int{"offset": &offset, "limit": &limit} {
		text := q.Get(name)
		if text == "" {
			continue
		}
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, name+" must be a whole number, zero or more", "BAD_REQUEST")
			return
		}
		*into = n
	}

	v, _ := s.Vault()
	page, err := v.ActivityLog(offset, limit)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// handleActivityClear forgets the log, and answers with the empty page that
// leaves.
func (s *Server) handleActivityClear(w http.ResponseWriter, r *http.Request) {
	v, _ := s.Vault()
	if err := v.ClearActivity(); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	page, err := v.ActivityLog(0, activityPageSize)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}
