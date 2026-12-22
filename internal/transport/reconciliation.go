package transport

import (
	"context"
	"errors"
	"net/http"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

type RunReconciler interface {
	Reconcile(context.Context, string, string, persistence.ReviewRequest) (persistence.ReviewResult, error)
}

func RegisterReconciliation(mux *http.ServeMux, runs persistence.Runs, service RunReconciler, readOnly bool) {
	mux.HandleFunc("GET /api/v3/runs/{id}/reconciliations/{rid}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || !validSelector(r.PathValue("id")) || !validSelector(r.PathValue("rid")) {
			writeError(w, http.StatusBadRequest, "invalid_review")
			return
		}
		v, err := runs.Review(r.Context(), r.PathValue("id"), r.PathValue("rid"))
		if err != nil {
			writeReadErrorCode(w, err, "reconciliation_not_found")
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("POST /api/v3/runs/{id}/reconcile", func(w http.ResponseWriter, r *http.Request) {
		if readOnly || service == nil {
			writeError(w, 503, "reconciliation_unavailable")
			return
		}
		key, valid := writeKey(r)
		var b persistence.ReviewRequest
		if !decodeJSONRequest(w, r, &fixedRequest{&b}, "invalid_review", "review_too_large") {
			return
		}
		if !valid || r.URL.RawQuery != "" || !validSelector(r.PathValue("id")) || !validSelector(b.Operation) || b.Seq < 1 || len(b.Note) > 2048 {
			writeError(w, 400, "invalid_review")
			return
		}
		v, err := service.Reconcile(r.Context(), r.PathValue("id"), key, b)
		switch {
		case errors.Is(err, persistence.ErrSubmissionConflict):
			writeError(w, 409, "idempotency_conflict")
		case errors.Is(err, persistence.ErrReleaseUnconfirmed):
			writeError(w, http.StatusServiceUnavailable, "original_release_unconfirmed")
		case errors.Is(err, persistence.ErrReviewEvidence):
			writeError(w, 422, "invalid_original_receipt")
		case err != nil:
			writeReadErrorCode(w, err, "run_not_found")
		default:
			status := 202
			if v.State == "already_closed" {
				status = 200
			}
			w.Header().Set("Location", "/api/v3/runs/"+v.Run+"/reconciliations/"+v.ID)
			writeJSON(w, status, v)
		}
	})
}
