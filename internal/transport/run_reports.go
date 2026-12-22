package transport

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

// ReportReader reads persisted reports asynchronously produced by Evaluation.
type ReportReader interface {
	FindReport(context.Context, string, string) (persistence.ReportView, error)
}

// RegisterRunReports mounts saved report lookup. The optional version selects
// that immutable version within the Run.
func RegisterRunReports(mux *http.ServeMux, reader ReportReader, generation string) error {
	if mux == nil || reader == nil || generation == "" {
		return errors.New("report queries require storage and recovery generation")
	}
	query := runQueries{generation: generation}
	mux.HandleFunc("GET /api/v3/runs/{id}/report", func(w http.ResponseWriter, r *http.Request) {
		runID := r.PathValue("id")
		if !validSelector(runID) {
			writeError(w, http.StatusBadRequest, "invalid_run_id")
			return
		}
		requested := ""
		if r.URL.RawQuery != "" {
			q, ok := exactVersionQuery(r, "version")
			if !ok {
				writeError(w, http.StatusBadRequest, "exact_report_version_required")
				return
			}
			requested = q.Get("version")
		}
		report, err := reader.FindReport(r.Context(), runID, requested)
		if err != nil {
			code := "run_not_found"
			if requested != "" {
				code = "report_version_not_found"
			}
			writeReadErrorCode(w, err, code)
			return
		}
		code := ""
		status := http.StatusOK
		if report.Body == nil {
			status = http.StatusConflict
			code = "report_pending"
			if report.State == "failed" {
				code = "report_generation_failed"
			}
		}
		writeJSON(w, status, struct {
			persistence.ReportView
			EventStreamVersion string `json:"event_stream_version"`
			Code               string `json:"code,omitempty"`
		}{report, query.version(runID), code})
	})
	return nil
}

type ReassessmentStore interface {
	Reassess(context.Context, string, string, evaluation.Reassessment) (persistence.EvaluationView, error)
	ListEvaluations(context.Context, string) ([]persistence.EvaluationView, error)
}

// RegisterReassessments exposes accepted jobs and published versions independently of Run submission.
func RegisterReassessments(mux *http.ServeMux, store ReassessmentStore, readOnly, ready bool) {
	mux.HandleFunc("GET /api/v3/runs/{id}/evaluations", func(w http.ResponseWriter, r *http.Request) {
		if !validSelector(r.PathValue("id")) || r.URL.RawQuery != "" {
			writeError(w, http.StatusBadRequest, "invalid_evaluation_request")
			return
		}
		items, err := store.ListEvaluations(r.Context(), r.PathValue("id"))
		if err != nil {
			writeReadErrorCode(w, err, "run_not_found")
			return
		}
		writeJSON(w, http.StatusOK, items)
	})
	mux.HandleFunc("POST /api/v3/runs/{id}/reevaluate", func(w http.ResponseWriter, r *http.Request) {
		if readOnly {
			writeError(w, http.StatusServiceUnavailable, "read_only")
			return
		}
		if !ready {
			writeError(w, http.StatusServiceUnavailable, "evaluation_unavailable")
			return
		}
		if !validSelector(r.PathValue("id")) || r.URL.RawQuery != "" {
			writeError(w, http.StatusBadRequest, "invalid_evaluation_request")
			return
		}
		key, valid := writeKey(r)
		if !valid {
			writeError(w, http.StatusBadRequest, "invalid_idempotency_key")
			return
		}
		var request evaluation.Reassessment
		if !decodeJSONRequest(w, r, &fixedRequest{&request}, "invalid_reevaluation", "reevaluation_too_large") {
			return
		}
		result, err := store.Reassess(r.Context(), r.PathValue("id"), key, request)
		switch {
		// A failed commit check may also wrap a lookup miss or conflict.
		// Preserve the original request key until acceptance is known.
		case errors.Is(err, persistence.ErrExecutionWriteUnknown):
			writeError(w, http.StatusServiceUnavailable, "reevaluation_unconfirmed")
		case errors.Is(err, persistence.ErrSubmissionConflict):
			writeError(w, http.StatusConflict, "idempotency_conflict")
		case errors.Is(err, persistence.ErrInitialReportPending):
			writeError(w, http.StatusConflict, "initial_report_pending")
		case errors.Is(err, evaluation.ErrInvalidRule):
			writeError(w, http.StatusUnprocessableEntity, "invalid_evaluation_rule")
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "run_not_found")
		case err != nil:
			writeError(w, http.StatusServiceUnavailable, "reevaluation_unconfirmed")
		default:
			status := http.StatusAccepted
			if result.State == "completed" || result.State == "failed" {
				status = http.StatusOK
			}
			w.Header().Set("Location", "/api/v3/runs/"+result.RunID+"/evaluations")
			writeJSON(w, status, result)
		}
	})
}
