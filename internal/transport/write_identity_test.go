package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

type writeProbe struct {
	ReassessmentStore
	calls int
	err   error
}

func (p *writeProbe) Submit(context.Context, string, persistence.Submission) (persistence.AcceptedRun, error) {
	p.calls++
	return persistence.AcceptedRun{}, p.err
}
func (p *writeProbe) Cancel(context.Context, string, string, persistence.Cancellation) (persistence.CancelResult, error) {
	p.calls++
	return persistence.CancelResult{}, p.err
}
func (p *writeProbe) Reconcile(context.Context, string, string, persistence.ReviewRequest) (persistence.ReviewResult, error) {
	p.calls++
	return persistence.ReviewResult{}, p.err
}
func (p *writeProbe) Reassess(context.Context, string, string, evaluation.Reassessment) (persistence.EvaluationView, error) {
	p.calls++
	return persistence.EvaluationView{}, p.err
}
func TestAmbiguousWriteKey(t *testing.T) {
	mux := http.NewServeMux()
	p := &writeProbe{}
	RegisterRunSubmission(mux, p, false)
	RegisterRunCancellation(mux, p, false, "g")
	RegisterReconciliation(mux, persistence.Runs{}, p, false)
	RegisterReassessments(mux, p, false, true)
	for suffix, body := range map[string]string{
		"":              `{"plan_id":"plan","plan_digest":"digest"}`,
		"/r/cancel":     `{"reason":"stop"}`,
		"/r/reconcile":  `{"operation_id":"op","receipt_seq":3}`,
		"/r/reevaluate": `{"rule_version":"http-recording-v1"}`,
	} {
		for _, keys := range [][]string{{"g:a", "g:b"}, {"g:a, g:b"}, {"g:a", "g:a"}, {"g:a"}} {
			req := httptest.NewRequest("POST", "/api/v3/runs"+suffix, strings.NewReader(body))
			for _, key := range keys {
				req.Header.Add("Idempotency-Key", key)
			}
			p.calls = 0
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if len(keys) == 1 && keys[0] == "g:a" {
				if p.calls != 1 || w.Code != 202 {
					t.Errorf("%s: single key got %d calls %d", suffix, w.Code, p.calls)
				}
			} else if w.Code != 400 || p.calls != 0 {
				t.Errorf("%s: %v got %d calls %d", suffix, keys, w.Code, p.calls)
			}
		}
	}
}
func TestCancelUnconfirmedPrecedesConflict(t *testing.T) {
	for _, cause := range []error{runtime.ErrCancellationUnconfirmed, persistence.ErrExecutionWriteUnknown, nil} {
		mux := http.NewServeMux()
		RegisterRunCancellation(mux, &writeProbe{err: errors.Join(cause, persistence.ErrSubmissionConflict)}, false, "g")
		req := httptest.NewRequest("POST", "/api/v3/runs/r/cancel", strings.NewReader(`{"reason":"stop"}`))
		req.Header.Set("Idempotency-Key", "stop")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if cause == nil {
			if w.Code != 409 {
				t.Errorf("conflict: %d", w.Code)
			}
		} else if w.Code != 503 || !strings.Contains(w.Body.String(), "stop_request_unconfirmed") || !strings.Contains(w.Body.String(), `"run_id":"r"`) {
			t.Errorf("%v: %d %s", cause, w.Code, w.Body.String())
		}
	}
}

func TestCancelInputBeforeRuntime(t *testing.T) {
	mux := http.NewServeMux()
	p := &writeProbe{}
	RegisterRunCancellation(mux, p, false, "g")
	const valid = `{"reason":"operator stop"}`
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"r/cancel", `{"reason":"a","reason":"b"}`, 400},
		{"r/cancel", `{"reason":"a","\u0072eason":"b"}`, 400},
		{"r/cancel", `{"Reason":"a"}`, 400},
		{"r/cancel", `{"reason":"a\u0000b"}`, 400},
		{"r/cancel", `{"reason":"` + string([]byte{255}) + `"}`, 400},
		{"r/cancel", `{"reason":null}`, 400},
		{"r/cancel", `{}`, 400},
		{"r/cancel", `{"reason":"  "}`, 400},
		{"r/cancel", `{"reason":"` + strings.Repeat("a", 1025) + `"}`, 400},
		{"%00/cancel", valid, 400},
		{"r/cancel?event_stream_version=", valid, 400},
		{"r/cancel?event_stream_version=old", valid, 409},
		{"r/cancel", valid, 202},
		{"r/cancel", `{"reason":" keep spaces "}`, 202},
	} {
		p.calls = 0
		req := httptest.NewRequest("POST", "/api/v3/runs/"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Idempotency-Key", "stop")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tc.want || (p.calls == 1) != (tc.want == 202) {
			t.Errorf("%s %.36s: got %d calls %d", tc.path, tc.body, w.Code, p.calls)
		}
	}
}

func TestAmbiguousReassessment(t *testing.T) {
	mux := http.NewServeMux()
	p := &writeProbe{}
	RegisterReassessments(mux, p, false, true)
	for _, body := range []string{
		`{"rule_version":"old","rule_\u0076ersion":"new"}`,
		`{"rule_version":"old","RULE_VERSION":"new"}`,
		`{"rule_version":"v1","minimum_flows":100,"minimum_flows":1}`,
		`{"rule_version":"v1","required":["bad\u0000record"]}`,
	} {
		req := httptest.NewRequest("POST", "/api/v3/runs/r/reevaluate", strings.NewReader(body))
		req.Header.Set("Idempotency-Key", "review")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 400 || p.calls != 0 {
			t.Errorf("%s: got %d, calls %d", body, w.Code, p.calls)
		}
	}
}

func TestReconciliationRejectsConflictingQuery(t *testing.T) {
	mux := http.NewServeMux()
	p := &writeProbe{}
	RegisterReconciliation(mux, persistence.Runs{}, p, false)
	for _, req := range []*http.Request{
		httptest.NewRequest("POST", "/api/v3/runs/r/reconcile?receipt_seq=4", strings.NewReader(`{"operation_id":"op","receipt_seq":3}`)),
		httptest.NewRequest("GET", "/api/v3/runs/r/reconciliations/a?reconcile_id=b", nil),
	} {
		req.Header.Set("Idempotency-Key", "key")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 400 || p.calls != 0 {
			t.Errorf("%s: got %d calls %d", req.URL, w.Code, p.calls)
		}
	}
}

func TestReviewBeforeAdmission(t *testing.T) {
	mux := http.NewServeMux()
	p := &writeProbe{}
	RegisterReconciliation(mux, persistence.Runs{}, p, false)
	const valid = `{"operation_id":"op","receipt_seq":3}`
	for _, tc := range []struct{ run, body string }{
		{"%00", valid},
		{"r", `{"operation_id":"op ","receipt_seq":3}`},
		{"r", `{"operation_id":"other","OPERATION_ID":"op","receipt_seq":3}`},
		{"r", `{"operation_id":"op","receipt_seq":2,"receipt_\u0073eq":3}`},
		{"r", `{"operation_id":"op","receipt_seq":3,"note":"a\u0000b"}`},
		{"r", `{"operation_id":"op","receipt_seq":3,"note":null}`},
	} {
		p.calls = 0
		req := httptest.NewRequest("POST", "/api/v3/runs/"+tc.run+"/reconcile", strings.NewReader(tc.body))
		req.Header.Set("Idempotency-Key", "key")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 400 || p.calls != 0 {
			t.Errorf("%s: got %d calls %d", tc.body, w.Code, p.calls)
		}
	}
}
