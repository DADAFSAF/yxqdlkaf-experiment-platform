package transport

import (
	"context"
	"database/sql"
	"errors"
	"go.opentelemetry.io/otel/propagation"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

// writeKey rejects repeated headers, including values joined by a proxy.
func writeKey(r *http.Request) (string, bool) {
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 {
		return "", false
	}
	key := keys[0]
	return key, len(key) > 0 && len(key) <= 256 && utf8.ValidString(key) && strings.TrimSpace(key) == key && !strings.ContainsAny(key, ",\x00")
}

func writeRetryMismatch(w http.ResponseWriter, err error) {
	var mismatch *persistence.RetryMismatch
	if errors.As(err, &mismatch) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"code": "retry_execution_mismatch", "field": mismatch.Field})
		return
	}
	writeError(w, http.StatusUnprocessableEntity, "retry_execution_mismatch")
}

func writeUnsupportedPlan(w http.ResponseWriter, err error) {
	const code = "execution_binding_not_supported"
	var diagnostic *planner.RelationshipError
	if errors.As(err, &diagnostic) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"code": code, "step_key": diagnostic.Step, "field": diagnostic.Field, "detail": diagnostic.Detail})
		return
	}
	writeError(w, http.StatusUnprocessableEntity, code)
}

// RunSubmitter accepts a persisted plan through the Runtime admission gate.
type RunSubmitter interface {
	Submit(context.Context, string, persistence.Submission) (persistence.AcceptedRun, error)
}

// RegisterRunSubmission mounts the common API used by all submission callers.
func RegisterRunSubmission(mux *http.ServeMux, service RunSubmitter, readOnly bool) {
	mux.HandleFunc("POST /api/v3/runs", func(w http.ResponseWriter, r *http.Request) {
		if readOnly {
			writeError(w, http.StatusServiceUnavailable, "read_only")
			return
		}
		if service == nil {
			writeError(w, http.StatusServiceUnavailable, "run_execution_unconfigured")
			return
		}
		if r.URL.RawQuery != "" {
			writeError(w, http.StatusBadRequest, "invalid_submission_query")
			return
		}
		key, valid := writeKey(r)
		generation, suffix, ok := strings.Cut(key, ":")
		if !valid || !ok || strings.TrimSpace(generation) == "" || strings.TrimSpace(suffix) == "" {
			writeError(w, http.StatusBadRequest, "invalid_submission_key")
			return
		}
		var request persistence.Submission
		fields := exactRequestFields{"plan_id": &request.PlanID, "plan_digest": &request.PlanDigest, "retry_of": &request.RetryOf}
		if !decodeJSONRequest(w, r, &fields, "invalid_run_json", "run_body_too_large") {
			return
		}
		if request.PlanID == "" || request.PlanDigest == "" {
			writeError(w, http.StatusBadRequest, "plan_id_and_digest_required")
			return
		}
		ctx := r.Context()
		if len(r.Header.Values("Traceparent")) == 1 {
			ctx = propagation.TraceContext{}.Extract(ctx, propagation.HeaderCarrier(r.Header))
		}
		accepted, err := service.Submit(ctx, key, request)
		if err != nil {
			switch {
			case errors.Is(err, persistence.ErrAdmissionCommitUnknown):
				writeError(w, http.StatusServiceUnavailable, "persistence_unavailable")
			case errors.Is(err, runtime.ErrSubmissionGeneration):
				writeError(w, http.StatusConflict, "submission_generation_changed")
			case errors.Is(err, runtime.ErrPlanGeneration):
				writeError(w, http.StatusConflict, "plan_generation_changed")
			case errors.Is(err, runtime.ErrRunSlotBusy):
				writeError(w, http.StatusConflict, "execution_slot_busy")
			case errors.Is(err, runtime.ErrRecoveryPending):
				writeError(w, http.StatusServiceUnavailable, "run_recovery_in_progress")
			case errors.Is(err, runtime.ErrIntakePaused):
				writeError(w, http.StatusServiceUnavailable, "run_intake_paused")
			case errors.Is(err, persistence.ErrSubmissionConflict):
				writeError(w, http.StatusConflict, "idempotency_conflict")
			case errors.Is(err, persistence.ErrPlanReferenceMismatch):
				writeError(w, http.StatusConflict, "plan_digest_conflict")
			case errors.Is(err, persistence.ErrRetrySourceNotFound):
				writeError(w, http.StatusNotFound, "retry_source_not_found")
			case errors.Is(err, persistence.ErrRetryBlocked):
				writeError(w, 409, "retry_not_released")
			case errors.Is(err, persistence.ErrRetryMismatch):
				writeRetryMismatch(w, err)
			case errors.Is(err, runtime.ErrUnsupportedPlan):
				writeUnsupportedPlan(w, err)
			case errors.Is(err, sql.ErrNoRows):
				writeError(w, http.StatusNotFound, "plan_not_found")
			default:
				writeError(w, http.StatusServiceUnavailable, "persistence_unavailable")
			}
			return
		}
		w.Header().Set("Location", "/api/v3/runs/"+accepted.RunID)
		writeJSON(w, http.StatusAccepted, struct {
			RunID  string `json:"run_id"`
			Status string `json:"status"`
		}{accepted.RunID, accepted.Status})
	})
}
