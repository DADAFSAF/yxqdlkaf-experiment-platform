package transport

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
)

type ReviewStore interface {
	Save(context.Context, retrospective.Draft) (retrospective.Revision, error)
	Load(context.Context, string, string) (retrospective.Revision, []retrospective.Report, error)
}

func RegisterRetrospectives(mux *http.ServeMux, store ReviewStore, source RunEvidenceSource, open OpenEvidenceBody, readOnly bool) {
	mux.HandleFunc("POST /api/v3/retrospectives", func(w http.ResponseWriter, r *http.Request) {
		if readOnly {
			writeError(w, http.StatusServiceUnavailable, "read_only")
			return
		}
		if r.URL.RawQuery != "" {
			writeError(w, http.StatusBadRequest, "invalid_retrospective_query")
			return
		}
		var draft retrospective.Draft
		if !decodeJSONRequest(w, r, &fixedRequest{&draft}, "invalid_retrospective", "retrospective_too_large") {
			return
		}
		rev, err := store.Save(r.Context(), draft)
		var conflict *retrospective.VersionConflict
		switch {
		case errors.As(err, &conflict):
			writeJSON(w, http.StatusConflict, map[string]string{
				"code":            "retrospective_version_conflict",
				"current_version": conflict.Current,
			})
		case errors.Is(err, retrospective.ErrInvalid):
			writeError(w, http.StatusUnprocessableEntity, "invalid_retrospective")
		case errors.Is(err, retrospective.ErrReference):
			writeError(w, http.StatusUnprocessableEntity, "invalid_report_reference")
		case errors.Is(err, retrospective.ErrConflict):
			writeError(w, http.StatusConflict, "retrospective_version_conflict")
		case err != nil:
			writeError(w, http.StatusServiceUnavailable, "retrospective_save_unconfirmed")
		default:
			w.Header().Set("Location", "/api/v3/retrospectives/"+rev.ID+"?version="+rev.Version)
			writeJSON(w, http.StatusCreated, rev)
		}
	})
	evidence := evidenceQueries{source: source, open: open}
	read := func(export bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !validSelector(r.PathValue("id")) {
				writeError(w, http.StatusBadRequest, "invalid_retrospective_id")
				return
			}
			query, ok := exactVersionQuery(r, "version")
			if !ok {
				writeError(w, http.StatusBadRequest, "exact_retrospective_version_required")
				return
			}
			rev, reports, err := store.Load(r.Context(), r.PathValue("id"), query.Get("version"))
			if err != nil {
				writeReadErrorCode(w, err, "retrospective_not_found")
				return
			}
			w.Header().Set("Cache-Control", "private, no-store")
			if !export {
				writeJSON(w, http.StatusOK, rev)
				return
			}
			body := retrospective.Markdown(rev, reports, func(ref retrospective.Reference, item evaluation.Evidence) string {
				return evidence.currentAvailability(r.Context(), ref, item)
			})
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="retrospective.md"`)
			_, _ = io.WriteString(w, body)
		}
	}
	mux.HandleFunc("GET /api/v3/retrospectives/{id}", read(false))
	mux.HandleFunc("GET /api/v3/retrospectives/{id}/export", read(true))
}

func (e evidenceQueries) currentAvailability(ctx context.Context, ref retrospective.Reference, item evaluation.Evidence) string {
	report := contract.Ref{ID: ref.ReportID, Version: ref.Version}
	view, err := e.source.FindEvidence(ctx, ref.RunID, item.ID, &report)
	if err != nil || view.Artifact == nil || view.Artifact.Ref != item.File {
		return "暂不可核验"
	}
	body := view.Artifact
	if state := artifact.Availability(body.Availability); state != artifact.Available {
		return exportFileState(state)
	}
	if body.ExpiredForNewUse {
		return "已到期，删除未确认"
	}
	if e.open == nil {
		return "暂不可核验"
	}
	reader, err := e.open(ctx, *body)
	if state, known := artifact.UnavailableState(err); known {
		return exportFileState(state)
	}
	switch {
	case errors.Is(err, artifact.ErrPastRetention):
		return "已到期，删除未确认"
	case errors.Is(err, artifact.ErrBodyMissing):
		return "缺失"
	case errors.Is(err, artifact.ErrIntegrity):
		return "损坏"
	case err != nil:
		return "暂不可核验"
	}
	if reader.Close() != nil {
		return "暂不可核验"
	}
	return "可用"
}

func exportFileState(state artifact.Availability) string {
	switch state {
	case artifact.Expired:
		return "已到期并删除"
	case artifact.CleanupPending:
		return "清理中，删除未确认"
	case artifact.Excluded:
		return "未纳入本恢复点"
	case artifact.Missing:
		return "缺失"
	case artifact.Corrupt:
		return "损坏"
	default:
		return "暂不可核验"
	}
}
