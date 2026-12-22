package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

// Only the deployment socket uses this handler. The two operations may
// overlap, but a second request of the same kind is rejected without queuing.
type onlineMaintenance struct {
	settings            config.DatabaseSettings
	index               persistence.ArtifactIndex
	lifecycle           *artifact.Lifecycle
	status              func() (runtime.IntakeStatus, error)
	backingUp, cleaning atomic.Bool
}

func (m *onlineMaintenance) allowed() bool {
	if m.settings.Isolated() || m.lifecycle == nil || m.status == nil {
		return false
	}
	state, err := (instance.IntakeStore{Root: m.settings.StateDir, Generation: m.settings.Generation}).Read()
	if err != nil || state.Mode != "normal" {
		return false
	}
	status, err := m.status()
	return err == nil && !status.RecoveryPending && !status.AdmissionPending
}

func (m *onlineMaintenance) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.ContentLength != 0 || r.URL.RawQuery != "" {
		http.Error(w, "invalid maintenance request", 400)
		return
	}
	var busy *atomic.Bool
	switch r.URL.Path {
	case "/backup":
		busy = &m.backingUp
	case "/cleanup":
		busy = &m.cleaning
	default:
		http.NotFound(w, r)
		return
	}
	limit, err := time.ParseDuration(r.Header.Get("Maintenance-Timeout"))
	if err != nil || limit <= 0 {
		http.Error(w, "invalid maintenance timeout", 400)
		return
	}
	if !busy.CompareAndSwap(false, true) {
		http.Error(w, "maintenance task already active", 409)
		return
	}
	defer busy.Store(false)
	if !m.allowed() {
		http.Error(w, "deployment recovery or admission unconfirmed", 503)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	defer cancel()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/backup" {
		parent := m.settings.BackupRoot
		point, digest, err := createPoint(ctx, m.settings, parent, backupSource{online: m.lifecycle})
		if err != nil {
			slog.Error("online backup failed", "error", err)
			http.Error(w, "online backup failed", 500)
			return
		}
		if err = writeBackupReceipt(w, point, digest, filepath.Join(parent, point.Point)); err != nil {
			slog.Warn("backup receipt delivery failed", "point_id", point.Point, "manifest_sha256", digest)
		}
		return
	}
	report, err := m.cleanup(ctx)
	if err != nil {
		slog.Error("artifact cleanup incomplete", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
	}
	_ = json.NewEncoder(w).Encode(report)
}

type cleanupReport struct {
	Expired  int  `json:"expired"`
	Deferred int  `json:"deferred"`
	Failed   int  `json:"failed"`
	Complete bool `json:"complete"`
}

func (m *onlineMaintenance) cleanup(ctx context.Context) (cleanupReport, error) {
	var report cleanupReport
	var cursor contract.Ref
	var first error
	for {
		refs, next, err := m.index.CleanupCandidates(ctx, cursor)
		if err != nil {
			return report, err
		}
		for _, ref := range refs {
			if err := ctx.Err(); err != nil {
				return report, err
			}
			err := m.lifecycle.Cleanup(ctx, ref)
			switch {
			case err == nil:
				report.Expired++
			case errors.Is(err, artifact.ErrArtifactInUse), errors.Is(err, artifact.ErrNotDue), errors.Is(err, artifact.ErrRetained):
				report.Deferred++
			default:
				report.Failed++
				if first == nil {
					first = err
				}
			}
		}
		if !next.Valid() {
			break
		}
		if !m.allowed() {
			return report, errors.New("cleanup interrupted by unresolved deployment state")
		}
		cursor = next
	}
	report.Complete = first == nil
	return report, first
}
