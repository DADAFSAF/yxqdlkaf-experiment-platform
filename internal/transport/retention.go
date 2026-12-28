package transport

import (
	"context"
	"errors"
	"net/http"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

type retentionRequest struct {
	Ref      contract.Ref  `json:"ref"`
	Project  string        `json:"project_id,omitempty"`
	Run      string        `json:"run_id,omitempty"`
	Evidence string        `json:"evidence_id,omitempty"`
	Report   *contract.Ref `json:"report,omitempty"`
}

func (v retentionRequest) valid() bool {
	if !v.Ref.Valid() {
		return false
	}
	if v.Project != "" {
		return validSelector(v.Project) && v.Run == "" && v.Evidence == "" && v.Report == nil
	}
	return validSelector(v.Run) && validSelector(v.Evidence) && (v.Report == nil || v.Report.Valid())
}

// Resolve the original scope again, never an arbitrary file ID or latest version.
func (v retentionRequest) resolve(ctx context.Context, source persistence.RunEvidenceReader) (persistence.IndexedArtifact, error) {
	if v.Project != "" {
		item, err := source.Artifacts.Find(ctx, v.Ref)
		if err != nil {
			return item, err
		}
		if item.Identity.UploadKey == "" || item.ProjectID != v.Project {
			return item, artifact.ErrNotIndexed
		}
		return item, nil
	}
	row, err := source.FindEvidence(ctx, v.Run, v.Evidence, v.Report)
	if err != nil {
		return persistence.IndexedArtifact{}, err
	}
	if row.Artifact == nil || row.Artifact.Ref != v.Ref {
		return persistence.IndexedArtifact{}, artifact.ErrNotIndexed
	}
	return *row.Artifact, nil
}

// RegisterRetention mounts a one-way, idempotent write on the live store only.
func RegisterRetention(mux *http.ServeMux, source persistence.RunEvidenceReader, life *artifact.Lifecycle) {
	mux.HandleFunc("POST /api/v3/artifacts/retain", func(w http.ResponseWriter, r *http.Request) {
		if life == nil {
			writeError(w, 503, "read_only")
			return
		}
		var req retentionRequest
		if !decodeJSONRequest(w, r, &fixedRequest{&req}, "invalid_retention", "retention_too_large") {
			return
		}
		if r.URL.RawQuery != "" || !req.valid() {
			writeError(w, 400, "invalid_retention")
			return
		}
		item, err := req.resolve(r.Context(), source)
		if err == nil && item.Availability == string(artifact.Available) {
			err = life.Retain(r.Context(), req.Ref)
			if err == nil || errors.Is(err, artifact.ErrUnavailable) || errors.Is(err, artifact.ErrLifecycleChanged) {
				// A cleanup intent can win between lookup and admission. Report the committed state.
				item, err = req.resolve(r.Context(), source)
			}
		}
		if err != nil {
			writeEvidenceError(w, err)
			return
		}
		if code, status := bodyReadStatus(item); status != 0 {
			writeError(w, status, code)
			return
		}
		if !item.Retained {
			writeError(w, 409, "artifact_unavailable")
			return
		}
		writeJSON(w, 200, sampleView(item, true))
	})
}
