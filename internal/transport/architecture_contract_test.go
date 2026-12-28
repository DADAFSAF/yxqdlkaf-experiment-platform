package transport

import (
	"context"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type auditRun struct {
	reads   int
	reviews []string
}

func (a *auditRun) Timeline(context.Context, string, int64, int) (persistence.TimelinePage, error) {
	a.reads++
	return persistence.TimelinePage{Snapshot: persistence.RunSnapshot{ID: "r", Status: "needs_review"}}, nil
}
func (a *auditRun) Reconcile(_ context.Context, run, key string, req persistence.ReviewRequest) (persistence.ReviewResult, error) {
	a.reviews = append(a.reviews, key)
	return persistence.ReviewResult{Run: run, Operation: req.Operation, ID: "review"}, nil
}
func TestArchitectureHistoryDoesNotReconcile(t *testing.T) {
	a := &auditRun{}
	mux := http.NewServeMux()
	if err := RegisterRunQueries(mux, a, "g"); err != nil {
		t.Fatal(err)
	}
	RegisterReconciliation(mux, persistence.Runs{}, a, false)
	_, _ = a.Reconcile(t.Context(), "r", "background", persistence.ReviewRequest{Operation: "op"})
	for range 2 {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v3/runs/r", nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), "needs_review") {
			t.Fatal(w.Code, w.Body)
		}
	}
	if a.reads != 2 || len(a.reviews) != 1 || a.reviews[0] != "background" {
		t.Fatal(a)
	}
	req := httptest.NewRequest("POST", "/api/v3/runs/r/reconcile", strings.NewReader(`{"operation_id":"op","receipt_seq":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "manual")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 202 || len(a.reviews) != 2 || a.reviews[1] != "manual" {
		t.Fatal(w.Code, w.Body, a)
	}
}
