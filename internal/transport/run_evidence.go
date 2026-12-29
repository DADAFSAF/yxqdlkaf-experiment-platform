package transport

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

// RunEvidenceSource supplies only stored evidence associations for the requested Run.
type RunEvidenceSource interface {
	ListEvidence(context.Context, string, string, int) ([]string, error)
	FindEvidence(context.Context, string, string, *contract.Ref) (persistence.RunEvidence, error)
}

// OpenEvidenceBody verifies and opens the exact artifact version. The live
// service passes Artifact's protected reader; the restored service passes its isolated reader.
type OpenEvidenceBody func(context.Context, persistence.IndexedArtifact) (io.ReadCloser, error)

// RegisterEvidenceQueries mounts Run-scoped metadata and download endpoints.
func RegisterEvidenceQueries(mux *http.ServeMux, repository RunEvidenceSource, open OpenEvidenceBody, writable bool) error {
	if mux == nil || repository == nil {
		return errors.New("evidence routes require a Run evidence repository")
	}
	routes := evidenceQueries{source: repository, open: open, writable: writable}
	mux.HandleFunc("GET /api/v3/runs/{id}/evidence", routes.list)
	mux.HandleFunc("GET /api/v3/runs/{id}/evidence/{evidence_id}", routes.metadata)
	mux.HandleFunc("GET /api/v3/runs/{id}/evidence/{evidence_id}/content", routes.content)
	return nil
}

type evidenceQueries struct {
	writable bool
	source   RunEvidenceSource
	open     OpenEvidenceBody
}

func (e evidenceQueries) list(w http.ResponseWriter, r *http.Request) {
	query, ok := selectorQuery(r, "after_id", "limit")
	if !ok || !validSelector(r.PathValue("id")) {
		writeError(w, http.StatusBadRequest, "invalid_evidence_query")
		return
	}
	limit := 100
	if raw := query.Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 500 {
			writeError(w, http.StatusBadRequest, "invalid_evidence_limit")
			return
		}
		limit = value
	}
	after := query.Get("after_id")
	ids, err := e.source.ListEvidence(r.Context(), r.PathValue("id"), after, limit+1)
	if err != nil {
		writeEvidenceError(w, err)
		return
	}
	more := len(ids) > limit
	if more {
		ids = ids[:limit]
	}
	if len(ids) > 0 {
		after = ids[len(ids)-1]
	}
	writeJSON(w, http.StatusOK, struct {
		IDs     []string `json:"evidence_ids"`
		Next    string   `json:"next_after_id"`
		HasMore bool     `json:"has_more"`
	}{ids, after, more})
}

func (e evidenceQueries) association(w http.ResponseWriter, r *http.Request) (persistence.RunEvidence, bool) {
	if !validSelector(r.PathValue("id")) || !validSelector(r.PathValue("evidence_id")) {
		writeError(w, http.StatusBadRequest, "invalid_evidence_query")
		return persistence.RunEvidence{}, false
	}
	var view *contract.Ref
	if r.URL.RawQuery != "" {
		query, ok := exactVersionQuery(r, "report_id", "report_version")
		if !ok {
			writeError(w, http.StatusBadRequest, "exact_report_version_required")
			return persistence.RunEvidence{}, false
		}
		view = &contract.Ref{ID: query.Get("report_id"), Version: query.Get("report_version")}
	}
	result, err := e.source.FindEvidence(r.Context(), r.PathValue("id"), r.PathValue("evidence_id"), view)
	if err != nil {
		writeEvidenceError(w, err)
		return persistence.RunEvidence{}, false
	}
	return result, true
}

type artifactEvidenceView struct {
	CopiedFrom   *persistence.ScriptSource `json:"copied_from,omitempty"`
	Retained     bool                      `json:"retained"`
	CanRetain    bool                      `json:"can_retain"`
	Ref          contract.Ref              `json:"ref"`
	Kind         contract.Ref              `json:"kind"`
	Name         string                    `json:"name"`
	SizeBytes    int64                     `json:"size_bytes"`
	SHA256       string                    `json:"sha256"`
	Availability string                    `json:"availability"`
	ExpiresAt    *time.Time                `json:"expires_at,omitempty"`
}

func (e evidenceQueries) metadata(w http.ResponseWriter, r *http.Request) {
	result, ok := e.association(w, r)
	if !ok {
		return
	}
	var body *artifactEvidenceView
	if indexed := result.Artifact; indexed != nil {
		view := sampleView(*indexed, e.writable)
		body = &view
	}
	writeJSON(w, http.StatusOK, struct {
		ID         string                `json:"evidence_id"`
		RunID      string                `json:"run_id"`
		StepKey    string                `json:"step_key,omitempty"`
		AttemptID  string                `json:"attempt_id,omitempty"`
		ObservedAt time.Time             `json:"observed_at"`
		GapReason  string                `json:"gap_reason,omitempty"`
		Artifact   *artifactEvidenceView `json:"artifact,omitempty"`
	}{result.ID, result.RunID, result.StepKey, result.AttemptID, result.ObservedAt, result.GapReason, body})
}

func (e evidenceQueries) content(w http.ResponseWriter, r *http.Request) {
	result, ok := e.association(w, r)
	if !ok {
		return
	}
	body := result.Artifact
	if body == nil {
		writeError(w, http.StatusConflict, "evidence_has_no_body")
		return
	}
	if code, status := bodyReadStatus(*body); status != 0 {
		writeError(w, status, code)
		return
	}
	if e.open == nil {
		writeError(w, http.StatusServiceUnavailable, "artifact_storage_unavailable")
		return
	}
	reader, err := e.open(r.Context(), *body)
	if err != nil {
		if state, known := artifact.UnavailableState(err); known {
			code, status := bodyReadStatus(persistence.IndexedArtifact{Availability: string(state)})
			writeError(w, status, code)
			return
		}
		if errors.Is(err, artifact.ErrUnavailable) || errors.Is(err, artifact.ErrPastRetention) {
			latest, ok := e.association(w, r)
			if !ok {
				return
			}
			if latest.Artifact != nil {
				if code, status := bodyReadStatus(*latest.Artifact); status != 0 {
					writeError(w, status, code)
					return
				}
			}
		}
		writeEvidenceError(w, err)
		return
	}
	defer reader.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": safeEvidenceName(body.OriginalName)}))
	w.Header().Set("Content-Length", strconv.FormatInt(body.Body.SizeBytes, 10))
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, reader)
}

func bodyReadStatus(body persistence.IndexedArtifact) (string, int) {
	switch artifact.Availability(body.Availability) {
	case artifact.Available:
		if body.ExpiredForNewUse {
			return "artifact_past_retention", http.StatusConflict
		}
		return "", 0
	case artifact.Expired:
		return "artifact_expired", http.StatusGone
	case artifact.CleanupPending:
		return "artifact_cleanup_pending", http.StatusConflict
	case artifact.Missing:
		return "artifact_body_missing", http.StatusConflict
	case artifact.Corrupt:
		return "artifact_body_corrupt", http.StatusConflict
	case artifact.Excluded:
		return "artifact_excluded_from_restore", http.StatusConflict
	default:
		return "artifact_storage_unavailable", http.StatusServiceUnavailable
	}
}

func writeEvidenceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, artifact.ErrNotIndexed):
		writeError(w, http.StatusNotFound, "run_evidence_not_found")
	case errors.Is(err, artifact.ErrPastRetention):
		writeError(w, http.StatusConflict, "artifact_past_retention")
	case errors.Is(err, artifact.ErrBodyMissing):
		writeError(w, http.StatusConflict, "artifact_body_missing")
	case errors.Is(err, artifact.ErrIntegrity):
		writeError(w, http.StatusConflict, "artifact_body_corrupt")
	case errors.Is(err, artifact.ErrUnavailable):
		writeError(w, http.StatusConflict, "artifact_unavailable")
	default:
		writeError(w, http.StatusServiceUnavailable, "artifact_storage_unavailable")
	}
}

func safeEvidenceName(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." || name == "/" {
		return "artifact"
	}
	return name
}
