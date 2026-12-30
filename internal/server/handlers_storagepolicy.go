package server

import (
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
