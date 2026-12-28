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

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

type planSourceProbe struct {
	called string
	err    error
}

func (p *planSourceProbe) Preview(context.Context, planner.PreviewRequest, int64, json.RawMessage) (planner.PreviewResult, error) {
	p.called = "preview"
	return planner.PreviewResult{}, p.err
}
func (p *planSourceProbe) RefreshRetry(context.Context, string, string) (planner.Snapshot, error) {
	p.called = "retry"
	return planner.Snapshot{}, p.err
}

func TestPlanSourceBoundary(t *testing.T) {
	const normal = `"scenario_id":"s","scenario_version":"v1"`
	const retry = `"retry_of":"run","source_plan_id":"plan"`
	mux := http.NewServeMux()
	p := &planSourceProbe{}
	if err := RegisterPreview(mux, &catalog.Catalog{}, p, 100, false); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		fields string
		err    error
		status int
		called string
	}{
		{normal, nil, 201, "preview"},
		{normal + `,"budget_ms":9223372036854`, nil, 201, "preview"},
		{normal + `,"budget_ms":9223372036855`, nil, 400, ""},
		{normal + `,"model_budget":{}`, nil, 400, ""},
		{normal + `,"model_budget":{"limit":null}`, nil, 400, ""},
		{normal + `,"model_budget":{"limit":0,"Limit":5}`, nil, 400, ""},
		{normal + `,"model_budget":{"limit":0}`, nil, 201, "preview"},
		{normal + `,"model_budget":{"limit":5,"pairs":[{"a":"left","A":"other","b":"right"}]}`, nil, 400, ""},
		{normal + `,"target_overrides":{"StepA":" target"}`, nil, 400, ""},
		{normal + `,"target_overrides":{" StepA":"target"}`, nil, 400, ""},
		{normal + `,"parameter_overrides":{" ":{"n":1}}`, nil, 400, ""},
		{normal + `,"target_overrides":{"StepA":null}`, nil, 400, ""},
		{normal + `,"target_overrides":{"StepA":"target"}`, nil, 201, "preview"},
		{normal + `,"parameter_overrides":{"record":null}`, nil, 400, ""},
		{normal + `,"target_overrides":{"s":"first","s":"second"}`, nil, 400, ""},
		{normal + `,"parameter_overrides":{"s":{"count":0,"count":3}}`, nil, 400, ""},
		{normal + `,"parameter_overrides":{"s":{"Key":0,"key":false,"text":"\\u0000"}}`, nil, 201, "preview"},
		{retry, nil, 201, "retry"},
		{retry + `,"budget_ms":null`, nil, 400, ""},
		{retry + `,"scenario_id":""`, nil, 400, ""},
		{retry + `,"target_overrides":null`, nil, 400, ""},
		{retry + `,"parameter_overrides":null`, nil, 400, ""},
		{retry + `,"model_budget":null`, nil, 400, ""},
		{normal + `,"retry_of":null`, nil, 400, ""},
		{normal + `,"source_plan_id":null`, nil, 400, ""},
		{normal + `,"scenario_id":"other"`, nil, 400, ""},
		{retry + `,"RETRY_OF":"other"`, nil, 400, ""},
		{normal, sql.ErrNoRows, 404, "preview"},
		{retry, sql.ErrNoRows, 404, "retry"},
		{normal, errors.Join(planner.ErrPlanUnavailable, sql.ErrNoRows), 503, "preview"},
		{retry, errors.Join(planner.ErrPlanUnavailable, sql.ErrNoRows), 503, "retry"},
	} {
		p.called, p.err = "", tc.err
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/v3/plans", strings.NewReader("{"+tc.fields+"}")))
		if w.Code != tc.status || p.called != tc.called || tc.status != 201 && w.Header().Get("Location") != "" {
			t.Errorf("%s (%v): got HTTP %d %q want %d %q", tc.fields, tc.err, w.Code, p.called, tc.status, tc.called)
		}
	}
}

func TestExactPlanAndSubmissionSelectors(t *testing.T) {
	mux := http.NewServeMux()
	p := &planSourceProbe{}
	if err := RegisterPreview(mux, &catalog.Catalog{}, p, 100, false); err != nil {
		t.Fatal(err)
	}
	if err := RegisterPlanQueries(mux, p); err != nil {
		t.Fatal(err)
	}
	submit := &writeProbe{}
	RegisterRunSubmission(mux, submit, false)
	for _, tc := range []struct{ path, body string }{
		{"/plans?retry_of=old", `{"scenario_id":"s","scenario_version":"v1"}`},
		{"/plans?budget_ms=5", `{"retry_of":"r","source_plan_id":"p"}`},
		{"/runs?retry_of=old", `{"plan_id":"p","plan_digest":"digest"}`},
		{"/plans/p?plan_id=other", ""}, {"/plans/%20p", ""},
		{"/capabilities/c/versions/v1?version=v2", ""}, {"/capabilities/c/versions/%00", ""},
	} {
		method := "GET"
		if tc.body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/api/v3"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Idempotency-Key", "g:k")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 400 || p.called != "" || submit.calls != 0 {
			t.Errorf("%s: HTTP %d, preview/read %q, submissions %d", tc.path, w.Code, p.called, submit.calls)
		}
		p.called = ""
		submit.calls = 0
	}
}

func (p *planSourceProbe) Find(context.Context, string) (planner.Snapshot, error) {
	p.called = "read"
	return planner.Snapshot{}, sql.ErrNoRows
}

func TestSubmissionExplicitRetry(t *testing.T) {
	mux := http.NewServeMux()
	p := &writeProbe{}
	RegisterRunSubmission(mux, p, false)
	for _, fields := range []string{`"retry_of":null`, `"retry_of":""`, `"retry_of":"  "`, `"retry_of":"old","retry_of":""`, `"plan_id":"other"`} {
		p.calls = 0
		req := httptest.NewRequest("POST", "/api/v3/runs", strings.NewReader(`{"plan_id":"plan","plan_digest":"digest",`+fields+"}"))
		req.Header.Set("Idempotency-Key", "g:k")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 400 || p.calls != 0 {
			t.Errorf("%s: HTTP %d calls %d", fields, w.Code, p.calls)
		}
	}
}

func TestRetrySubmissionDiagnostics(t *testing.T) {
	source := planner.Snapshot{}
	source.Scenario.ID, source.Scenario.Version, source.Digest = "s", "v1", "a"
	for _, field := range []string{"scenario_id", "scenario_version", "plan_digest", "retry_of", "plan_id"} {
		candidate := source
		status, code := 422, "retry_execution_mismatch"
		var err error
		switch field {
		case "scenario_id":
			candidate.Scenario.ID = "another"
		case "scenario_version":
			candidate.Scenario.Version = "v2"
		case "plan_digest":
			candidate.Digest = "b"
		case "retry_of":
			err, status, code = persistence.ErrRetrySourceNotFound, 404, "retry_source_not_found"
		case "plan_id":
			err, status, code = sql.ErrNoRows, 404, "plan_not_found"
		}
		if err == nil {
			err = persistence.MatchRetry(source, candidate)
		}
		mux := http.NewServeMux()
		RegisterRunSubmission(mux, &writeProbe{err: err}, false)
		req := httptest.NewRequest("POST", "/api/v3/runs", strings.NewReader(`{"plan_id":"p","plan_digest":"a","retry_of":"run"}`))
		req.Header.Set("Idempotency-Key", "g:k")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		var got struct{ Code, Field string }
		if json.Unmarshal(w.Body.Bytes(), &got) != nil || w.Code != status || got.Code != code || status == 422 && got.Field != field {
			t.Errorf("%s: %d %s", field, w.Code, w.Body.String())
		}
	}
}

func TestFrozenBindingDiagnostic(t *testing.T) {
	mux := http.NewServeMux()
	err := errors.Join(runtime.ErrUnsupportedPlan, &planner.RelationshipError{Step: "record", Field: "parameters.durationSeconds", Detail: "value outside capability limits"})
	if e := RegisterPreview(mux, &catalog.Catalog{}, &planSourceProbe{err: err}, 100, false); e != nil {
		t.Fatal(e)
	}
	RegisterRunSubmission(mux, &writeProbe{err: err}, false)
	for route, body := range map[string]string{"plans": `{"retry_of":"r","source_plan_id":"p"}`, "runs": `{"plan_id":"p","plan_digest":"digest"}`} {
		req := httptest.NewRequest("POST", "/api/v3/"+route, strings.NewReader(body))
		req.Header.Set("Idempotency-Key", "g:k")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		var got map[string]string
		if w.Code != 422 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got["code"] != "execution_binding_not_supported" || got["step_key"] != "record" || got["field"] != "parameters.durationSeconds" || got["detail"] != "value outside capability limits" {
			t.Fatalf("%s: %d %s", route, w.Code, w.Body.String())
		}
	}
}

func TestLegacyPlanDoesNotInferSelection(t *testing.T) {
	w := httptest.NewRecorder()
	step := planner.ExecutionStep{ID: "old", Binding: planner.ExecutionBinding{Provider: contract.Ref{ID: "tool", Version: "v1"}}}
	writePlanView(w, http.StatusOK, planner.Snapshot{Execution: planner.Execution{Steps: []planner.ExecutionStep{step}}})
	var p struct{ Steps []map[string]json.RawMessage }
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || len(p.Steps) != 1 {
		t.Fatal(w.Body.String())
	}
	if _, ok := p.Steps[0]["basis"]; ok || p.Steps[0]["provider"] == nil {
		t.Fatal(w.Body.String())
	}
}
