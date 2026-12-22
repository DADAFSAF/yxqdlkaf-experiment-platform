package transport

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

type reassessmentFailure struct {
	ReassessmentStore
	cause error
}

func (s reassessmentFailure) Reassess(context.Context, string, string, evaluation.Reassessment) (persistence.EvaluationView, error) {
	return persistence.EvaluationView{}, s.cause
}

func TestReassessmentRunSelector(t *testing.T) {
	mux := http.NewServeMux()
	RegisterReassessments(mux, reassessmentFailure{cause: sql.ErrNoRows}, false, true)
	for _, tc := range []struct{ method, path string }{
		{"POST", "%00/reevaluate"}, {"POST", "run/reevaluate?version=v2"}, {"GET", "%ff/evaluations"}, {"GET", "run/evaluations?version=v2"},
	} {
		req := httptest.NewRequest(tc.method, "/api/v3/runs/"+tc.path, strings.NewReader(`{"rule_version":"http-recording-v1"}`))
		req.Header.Set("Idempotency-Key", "original")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 400 {
			t.Errorf("%s: HTTP %d", tc.path, w.Code)
		}
	}
}

func TestReassessmentCommitUncertainty(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cause  error
		status int
		code   string
	}{
		{"lookup missed after commit", errors.Join(persistence.ErrExecutionWriteUnknown, sql.ErrNoRows), 503, "reevaluation_unconfirmed"},
		{"conflicting lookup after commit", errors.Join(persistence.ErrExecutionWriteUnknown, persistence.ErrSubmissionConflict), 503, "reevaluation_unconfirmed"},
		{"missing run", sql.ErrNoRows, 404, "run_not_found"},
		{"conflicting request", persistence.ErrSubmissionConflict, 409, "idempotency_conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			RegisterReassessments(mux, reassessmentFailure{cause: tc.cause}, false, true)
			req := httptest.NewRequest(http.MethodPost, "/api/v3/runs/run/reevaluate", strings.NewReader(`{"rule_version":"http-recording-v1"}`))
			req.Header.Set("Idempotency-Key", "original")
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			var result struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.status || result.Code != tc.code {
				t.Fatalf("got %d %s, want %d %s", w.Code, result.Code, tc.status, tc.code)
			}
		})
	}
}
