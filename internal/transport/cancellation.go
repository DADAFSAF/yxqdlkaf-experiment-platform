package transport

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

// RunCanceller accepts a stop request through the original live Runtime.
type RunCanceller interface {
	Cancel(context.Context, string, string, persistence.Cancellation) (persistence.CancelResult, error)
}

// RegisterRunCancellation mounts the same cancellation endpoint for all callers.
func RegisterRunCancellation(mux *http.ServeMux, service RunCanceller, readOnly bool, generation string) {
	mux.HandleFunc("POST /api/v3/runs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		if readOnly {
			writeError(w, http.StatusServiceUnavailable, "read_only")
			return
		}
		if service == nil {
			writeError(w, http.StatusServiceUnavailable, "run_execution_unconfigured")
			return
		}
		// Console pins the stop to the deployment snapshot it displayed.
		// Direct clients without a query retain the original Run-scoped API.
		runID := r.PathValue("id")
		if !validSelector(runID) {
			writeError(w, http.StatusBadRequest, "invalid_cancellation")
			return
		}
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			q, ok := exactVersionQuery(r, "event_stream_version")
			if !ok {
				writeError(w, http.StatusBadRequest, "invalid_cancel_query")
				return
			}
			if q.Get("event_stream_version") != (runQueries{generation: generation}).version(runID) {
				writeError(w, http.StatusConflict, "event_stream_changed")
				return
			}
		}
		// Free text preserves surrounding whitespace for idempotent retries.
		type cancelReason string
		var reason cancelReason
		fields := exactRequestFields{"reason": &reason}
		if !decodeJSONRequest(w, r, &fields, "invalid_cancellation_json", "cancel_body_too_large") {
			return
		}
		body := persistence.Cancellation{Reason: string(reason)}
		key, valid := writeKey(r)
		if !valid || !runtime.ValidCancellationReason(body.Reason) {
			writeError(w, http.StatusBadRequest, "invalid_cancellation")
			return
		}
		result, err := service.Cancel(r.Context(), runID, key, body)
		if err != nil {
			switch {
			case errors.Is(err, runtime.ErrInvalidCancellation):
				writeError(w, http.StatusBadRequest, "invalid_cancellation")
			case errors.Is(err, runtime.ErrCancellationUnconfirmed), errors.Is(err, persistence.ErrExecutionWriteUnknown):
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "stop_request_unconfirmed", "run_id": runID})
			case errors.Is(err, persistence.ErrSubmissionConflict):
				writeError(w, http.StatusConflict, "idempotency_conflict")
			case errors.Is(err, sql.ErrNoRows):
				writeError(w, http.StatusNotFound, "run_not_found")
			case errors.Is(err, persistence.ErrNoLiveStop):
				writeError(w, http.StatusConflict, "run_recovery_in_progress")
			default:
				writeError(w, http.StatusServiceUnavailable, "persistence_unavailable")
			}
			return
		}
		status := http.StatusAccepted
		if result.Terminal() {
			status = http.StatusOK
		}
		w.Header().Set("Location", "/api/v3/runs/"+runID)
		writeJSON(w, status, result)
	})
}
