package server

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Storage policies over HTTP: the named policies, and which folder has which.
// See vault/storagepolicy.go for what a policy is and where it is honoured;
// this file is only the door to it.

// storagePolicyRequest is a policy as the browser sends it.
type storagePolicyRequest struct {
	Name string `json:"name"`

	// Accounts and Scheme are the default clouds, as POST /api/vault/defaults
	// takes them: no accounts follows the vault's default.
	Accounts []string `json:"accounts"`
	Scheme   string   `json:"scheme"`

	// Replicate is true, false, or null to leave the folder's own setting
	// and its parents' to decide.
	Replicate *bool `json:"replicate"`

	// ReplicaAccounts and ReplicaScheme are the replication clouds, as
	// PUT /api/vault/replication takes them, except that an account that
	// already has a replica folder may leave it out. None follows the
	// vault's replication clouds.
	ReplicaAccounts []vault.ReplicaAccount `json:"replica_accounts"`
	ReplicaScheme   string                 `json:"replica_scheme"`

	QuotaBytes int64 `json:"quota_bytes"`
}

func (req storagePolicyRequest) settings() (vault.StoragePolicySettings, error) {
	scheme, err := parseSchemeField(req.Scheme)
	if err != nil {
		return vault.StoragePolicySettings{}, err
	}
	replicaScheme, err := parseReplicaScheme(req.ReplicaScheme)
	if err != nil {
		return vault.StoragePolicySettings{}, err
	}
	return vault.StoragePolicySettings{
		Name:            req.Name,
		Accounts:        req.Accounts,
		Scheme:          scheme,
		Replicate:       req.Replicate,
		ReplicaAccounts: req.ReplicaAccounts,
		ReplicaScheme:   replicaScheme,
		QuotaBytes:      req.QuotaBytes,
	}, nil
}

// handleStoragePolicies lists the policies, each with the folders it is
// assigned to and what they hold.
func (s *Server) handleStoragePolicies(w http.ResponseWriter, r *http.Request) {
	v, _ := s.Vault()
	policies, err := v.StoragePolicies()
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"policies": policies})
}

// handleStoragePolicySet creates a policy, or with an id in the path changes
// that one.
func (s *Server) handleStoragePolicySet(w http.ResponseWriter, r *http.Request) {
	var req storagePolicyRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	settings, err := req.settings()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	policy, err := v.SetStoragePolicy(r.PathValue("id"), settings)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	status := http.StatusOK
	if r.PathValue("id") == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, policy)
}

// handleStoragePolicyDelete removes a policy and unassigns it everywhere.
func (s *Server) handleStoragePolicyDelete(w http.ResponseWriter, r *http.Request) {
	v, _ := s.Vault()
	if err := v.DeleteStoragePolicy(r.PathValue("id")); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// storagePolicyAssignRequest gives a folder a policy. An empty policy takes
// the folder's own away, leaving it to follow whatever is above it.
type storagePolicyAssignRequest struct {
	Path   string `json:"path"`
	Policy string `json:"policy"`
}

// handleStoragePolicyAssign assigns, and answers with the folder's standing
// afterwards: the policy it now follows and the quotas that hold for it.
func (s *Server) handleStoragePolicyAssign(w http.ResponseWriter, r *http.Request) {
	var req storagePolicyAssignRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required", "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	if err := v.AssignStoragePolicy(req.Path, req.Policy); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	standing, err := v.FolderStoragePolicy(req.Path)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"storage_policy": standing})
}

// handleStoragePolicyPrecheck answers what enforcing the policy on a folder
// would do — or, where it cannot be enforced, why not — without doing any of
// it. The answer comes out of the index alone. See vault/policyenforce.go.
func (s *Server) handleStoragePolicyPrecheck(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if path == "" {
		writeError(w, http.StatusBadRequest, "path is required", "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	check, err := v.PlanStoragePolicyEnforcement(path)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, check)
}

// storagePolicyEnforceRequest names the folder whose own policy is enforced.
type storagePolicyEnforceRequest struct {
	Path string `json:"path"`
}

// handleStoragePolicyEnforce brings the files under a folder onto its
// policy's default clouds. The precheck is asked first, and a policy that
// cannot be enforced is refused with 409 and the precheck's own reason, the
// precheck riding along — nothing starts.
//
// What does start is a move between clouds like any other, so it runs the way
// the browser's moves do: detached, on the machine, reported by
// GET /api/relocate/runs and stopped by DELETE /api/relocate/runs/{run}. The
// answer is 202 and the run.
func (s *Server) handleStoragePolicyEnforce(w http.ResponseWriter, r *http.Request) {
	var req storagePolicyEnforceRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required", "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	check, err := v.PlanStoragePolicyEnforcement(req.Path)
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	if !check.Possible {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": check.Reason, "code": "ENFORCE_BLOCKED", "precheck": check,
		})
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), relocateTimeout)
	ticket, err := s.relocations.start("Storage policy “"+check.Policy+"” — "+check.Dir, true, cancel)
	if err != nil {
		cancel()
		writeError(w, http.StatusConflict, err.Error(), "RELOCATE_BUSY")
		return
	}
	go func() {
		defer cancel()
		report, err := v.EnforceStoragePolicy(ctx, check.Dir, func(p vault.RelocationProgress) {
			ticket.update(p)
			// As for any move: work with nobody watching is still use.
			s.noteExternalActivity()
		})
		// Stopped is not failed: every file that finished is committed, and
		// enforcing again picks up the rest.
		cancelled := ctx.Err() != nil
		if err != nil && (cancelled || errors.Is(err, vault.ErrCannotEnforce)) {
			// The second is the folder brought into line between the precheck
			// and the run — by a move somebody else made — which is the
			// outcome asked for, not a failure.
			err = nil
		}
		ticket.finish(report, err, cancelled)
	}()

	writeJSON(w, http.StatusAccepted, map[string]any{"run": s.relocations.forRun(ticket.id), "precheck": check})
}
