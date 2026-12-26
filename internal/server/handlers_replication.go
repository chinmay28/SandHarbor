package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/chinmay28/SandHarbor/internal/archive"
	"github.com/chinmay28/SandHarbor/internal/vault"
)

// Replication over HTTP: the policy, what replicates, and the worker that
// makes the copies while the vault is open. See vault/replica.go for what a
// replica is; this file is only the door to it.

// replicationTick is how often the loop asks whether a replica is wanted.
const replicationTick = 20 * time.Second

// replicationMaxSleep caps how long the loop trusts a wait the meter gave it.
const replicationMaxSleep = 5 * time.Minute

// replicationLoop makes replicas, several files abreast and at the policy's
// pace, while the vault is unlocked, and does nothing at all while it is
// locked.
//
// The tick is only how often it asks whether there is anything to do. Once
// there is, a run goes on from one file to the next until nothing more can be
// started (vault.ReplicateRun) — a folder of photographs is tens of
// thousands of small files, and one a tick would be weeks of them.
func (s *Server) replicationLoop() {
	ticker := time.NewTicker(replicationTick)
	defer ticker.Stop()

	var notBefore time.Time
	for range ticker.C {
		v, err := s.Vault()
		if err != nil || !v.RunsBackgroundWork() {
			continue
		}
		if time.Now().Before(notBefore) {
			continue
		}

		step, err := s.replicateRun(v)
		if err != nil && !errors.Is(err, vault.ErrLocked) {
			// Locked between the check and the run is ordinary.
			log.Printf("replication: %v", err)
		}

		now := time.Now()
		switch {
		case step.Idle:
			notBefore = now.Add(time.Minute)
		case step.Wait > replicationMaxSleep:
			notBefore = now.Add(replicationMaxSleep)
		case step.Wait > 0:
			notBefore = now.Add(step.Wait)
		}
	}
}

// replicateRun runs the worker until it has nothing it can start, with the
// idle timer held off for as long as that takes, and no longer. It stops
// taking up files the moment this machine is no longer the one that does the
// vault's background work.
func (s *Server) replicateRun(v *vault.Vault) (vault.ReplicateStep, error) {
	done := make(chan struct{})
	defer close(done)
	go func() {
		keep := time.NewTicker(time.Minute)
		defer keep.Stop()
		for {
			select {
			case <-done:
				return
			case <-keep.C:
				s.noteExternalActivity()
			}
		}
	}()

	return v.ReplicateRun(context.Background(), vault.ReplicateRunOptions{
		Continue: v.RunsBackgroundWork,
		OnStep:   logReplicateStep,
	})
}

// logReplicateStep writes one file's outcome to the server's log.
func logReplicateStep(step vault.ReplicateStep) {
	switch {
	case step.Done && step.ToppedUp:
		log.Printf("topped up the replica of %s (%s)", step.Path, formatBytes(step.Bytes))
	case step.Done && step.Short:
		log.Printf("replicated %s (%s), short of a shard for now", step.Path, formatBytes(step.Bytes))
	case step.Done:
		log.Printf("replicated %s (%s)", step.Path, formatBytes(step.Bytes))
	}
	if step.Warning != "" {
		log.Printf("replication: %s", step.Warning)
	}
}

// handleReplicationStatus says what the policy is and how far it has got.
func (s *Server) handleReplicationStatus(w http.ResponseWriter, r *http.Request) {
	v, _ := s.Vault()
	status, err := v.ReplicationStatus(time.Now())
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	primary, err := v.PrimaryStatus()
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	// Where the copies are being made, so a machine that is not making them
	// says so rather than showing a run as though it were its own.
	writeJSON(w, http.StatusOK, struct {
		vault.ReplicationStatus
		RunsHere bool   `json:"runs_here"`
		Primary  string `json:"primary"`
	}{status, primary.RunsHere, primary.Primary})
}

// replicationRequest is the policy as the browser sends it.
type replicationRequest struct {
	Accounts []vault.ReplicaAccount `json:"accounts"`
	// Scheme is "k-of-n", "whole", or empty for the default the count names.
	Scheme      string `json:"scheme"`
	BytesPerDay int64  `json:"bytes_per_day"`
	Paused      bool   `json:"paused"`
}

// handleReplicationSet sets the policy, or clears it with no accounts.
func (s *Server) handleReplicationSet(w http.ResponseWriter, r *http.Request) {
	var req replicationRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	scheme, err := parseReplicaScheme(req.Scheme)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}

	v, _ := s.Vault()
	if err := v.SetReplication(vault.ReplicationSettings{
		Accounts:    req.Accounts,
		Scheme:      scheme,
		BytesPerDay: req.BytesPerDay,
		Paused:      req.Paused,
	}); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	status, err := v.ReplicationStatus(time.Now())
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// parseReplicaScheme reads a replica's code: "k-of-n" as an upload's is
// written, "whole" for the single-cloud copy, or nothing.
func parseReplicaScheme(raw string) (archive.Scheme, error) {
	if strings.EqualFold(strings.TrimSpace(raw), "whole") {
		return archive.WholeCopy, nil
	}
	return parseSchemeField(raw)
}

// replicateRequest says whether a folder or a file is replicated. Enabled is
// a pointer so that null means "back to inheriting".
type replicateRequest struct {
	Path    string `json:"path"`
	Enabled *bool  `json:"enabled"`
}

// handleReplicateSet flags a folder or a file.
func (s *Server) handleReplicateSet(w http.ResponseWriter, r *http.Request) {
	var req replicateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required", "BAD_REQUEST")
		return
	}
	v, _ := s.Vault()
	if err := v.SetReplicate(req.Path, req.Enabled); err != nil {
		vaultErrorResponse(w, err)
		return
	}
	status, err := v.ReplicationStatus(time.Now())
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// handleReplicaDrop erases one file's replica now, rather than leaving it
// for a sweep. The file's own parts are untouched.
func (s *Server) handleReplicaDrop(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := contextWithTimeout(r, 10*time.Minute)
	defer cancel()

	v, _ := s.Vault()
	warnings, err := v.DropReplica(ctx, r.PathValue("id"))
	if err != nil {
		vaultErrorResponse(w, err)
		return
	}
	if warnings == nil {
		warnings = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"warnings": warnings})
}

// readSourceParam reads where a content request wants its bytes from.
func readSourceParam(r *http.Request) (vault.ReadSource, error) {
	return vault.ParseReadSource(r.URL.Query().Get("from"))
}
