package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

// Each endpoint accepts its own input contract and claims success even when
// its records are out of order. Only the frozen rule decides the outcome.
func projectTaskEndpoint(t *testing.T, input map[string]any, rule contract.RecordAssertion, starts *atomic.Int32) string {
	t.Helper()
	var operation atomic.Pointer[string]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" && r.URL.Path == "/jobs" {
			starts.Add(1)
			id := r.Header.Get("Idempotency-Key")
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || id == "" || body["request"] != id || len(body) != 4 ||
				body["model_calls"] != float64(1) || body["ttl"] == nil || !reflect.DeepEqual(body["input"], input) {
				t.Error("incorrect project input or unexpected parameters")
				w.WriteHeader(400)
				return
			}
			operation.Store(&id)
			json.NewEncoder(w).Encode(map[string]string{"job": id})
			return
		}
		id := operation.Load()
		if r.Method != "GET" || id == nil || r.URL.Path != "/jobs/"+*id {
			t.Error("unexpected task lookup")
			w.WriteHeader(404)
			return
		}
		records := map[string]any{rule.SourceField: *id, rule.Field: []string{rule.Required[1], rule.Required[0]}, "private": "not-for-the-report"}
		json.NewEncoder(w).Encode(map[string]any{"job": *id, "state": "OK", "released": true, "usage_complete": true,
			"real_model_calls": 1, "total_tokens": 12, "cost_usd_micros": 0, "execution_ms": 13,
			"result": map[string]any{"schema_version": rule.Schema, "business": records, "passed": true}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestHTTPTaskProjectRules(t *testing.T) {
	var startsA, startsB atomic.Int32
	inputA := map[string]any{"context": "A", "day": "2026-12-01"}
	inputB := map[string]any{"policy": "B", "count": float64(4), "strict": false}
	ruleA := contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "inventory/1", SourceField: "owner", Field: "items", Required: []string{"x", "y"}}
	ruleB := contract.RecordAssertion{Version: contract.ExactSequenceV1, Schema: "review/2", SourceField: "request_id", Field: "events", Required: []string{"open", "close"}}
	task := func(project, origin, context string, fields map[string]string, rule contract.RecordAssertion) config.HTTPTask {
		return config.HTTPTask{Registration: config.Registration{Authority: "test", ID: project + "-target", Revision: "1"},
			ProjectID: project, Origin: origin, Start: "/jobs", Inspect: "/jobs/{handle}", RequestKey: "request", TimeoutKey: "ttl",
			Handle: "job", Status: "state", Released: "released", States: map[string]string{"OK": "succeeded", "BUSY": "running", "FAIL": "failed"},
			Model: &config.TaskModel{Calls: 1, InputFields: fields, Comparison: contract.ComparisonProfile{Model: "m", Environment: "env", Tools: "tools", ContextField: context}, Assertion: rule}}
	}
	a := task("alpha", projectTaskEndpoint(t, inputA, ruleA, &startsA), "context", map[string]string{"context": "string", "day": "date"}, ruleA)
	b := task("beta", projectTaskEndpoint(t, inputB, ruleB, &startsB), "policy", map[string]string{"policy": "string", "count": "integer", "strict": "boolean"}, ruleB)
	bindings := func() string { return replayConfig(t, config.PreviewSettings{HTTPTasks: []config.HTTPTask{a, b}}) }
	settings := config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: bindings()}
	h, db := replayService(t, settings)
	var catalog struct {
		Targets []transport.ModelTarget `json:"model_targets"`
	}
	replayCall(t, h, "capabilities/task.http.execute/versions/v1", "", nil, 200, &catalog)
	for _, task := range []config.HTTPTask{a, b} {
		if !slices.ContainsFunc(catalog.Targets, func(target transport.ModelTarget) bool {
			return target.Project == task.ProjectID && target.Target == task.ID &&
				target.Context == task.Model.Comparison.ContextField && target.Calls == task.Model.Calls &&
				reflect.DeepEqual(target.Fields, task.Model.InputFields)
		}) {
			t.Fatalf("wrong catalog input contract for %s: %+v", task.ProjectID, catalog.Targets)
		}
	}
	save := func(target config.HTTPTask, input map[string]any, from *contract.Ref) map[string]string {
		t.Helper()
		step := map[string]any{"id": "check", "target": target.ID, "capability": capability.HTTPTaskRef, "parameters": map[string]any{"timeoutSeconds": 5, "input": input}}
		draft := map[string]any{"project_id": target.ProjectID, "name": "check", "steps": []any{step}}
		if from != nil {
			draft["from"] = from
		}
		var scene scenario.Version
		replayCall(t, h, "scenarios", "", draft, 201, &scene)
		d := scene.Definition
		if d.ProjectID != target.ProjectID || !reflect.DeepEqual(d.From, from) {
			t.Fatal("incorrect project or copy source")
		}
		return map[string]string{"scenario_id": d.Ref.ID, "scenario_version": d.Ref.Version}
	}
	freeze := func(request map[string]string) map[string]string {
		t.Helper()
		var plan planner.PlanRef
		replayCall(t, h, "plans", "", request, 201, &plan)
		return map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
	}
	run := func(body map[string]string, key string, rule contract.RecordAssertion, status, reason string) (string, evaluation.RecordCheck) {
		t.Helper()
		var accepted struct {
			ID string `json:"run_id"`
		}
		replayCall(t, h, "runs", key, body, 202, &accepted)
		report := awaitReplay(t, h, accepted.ID)
		if len(report.Assertions) != 1 || len(report.Remote) != 1 {
			t.Fatalf("missing assessment: %+v", report)
		}
		c := report.Assertions[0]
		if c.Step != "check" || c.OperationID == "" || c.OperationID != report.Remote[0].OperationID || !reflect.DeepEqual(c.Rule, rule) || c.Status != status || c.Reason != reason {
			t.Fatalf("wrong project assessment: %+v", c)
		}
		return "runs/" + accepted.ID, c
	}
	first := save(a, inputA, nil)
	source := contract.Ref{ID: first["scenario_id"], Version: first["scenario_version"]}
	var refusal struct {
		Code, Field string
		Step        string `json:"step_key"`
	}
	replayCall(t, h, "plans", "", save(b, inputA, &source), 422, &refusal)
	if refusal.Code != "invalid_plan" || refusal.Field != "parameters.input" || refusal.Step != "check" || startsA.Load()+startsB.Load() != 0 {
		t.Fatalf("wrong input rejection: %+v", refusal)
	}
	run(freeze(first), "test:alpha", ruleA, "passed", "required_records_present")
	second := save(b, inputB, &source)
	path, original := run(freeze(second), "test:beta", ruleB, "failed", "record_sequence_mismatch")
	pending := freeze(second)
	h.(*serviceWithShutdown).Shutdown()
	proxyOK(t, db.Close())

	// Change only the rule. Outstanding plans must not pick up the new scoring policy.
	b.Model.Assertion.Version = contract.RequiredRecordsV1
	settings.PreviewBindingsPath = bindings()
	h, db = replayService(t, settings)
	var rejected struct{ Code string }
	replayCall(t, h, "runs", "test:stale", pending, 422, &rejected)
	if rejected.Code != "execution_binding_not_supported" {
		t.Fatalf("unexpected rejection: %+v", rejected)
	}
	var accepted persistence.EvaluationView
	replayCall(t, h, path+"/reevaluate", "test:reassess", map[string]string{"rule_version": evaluation.HTTPTaskRule}, 202, &accepted)
	waitEvaluation(t, db, accepted.ID, "completed")
	for _, version := range []string{"v1", "v2"} {
		var report persistence.ReportView
		replayCall(t, h, path+"/report?version="+version, "", nil, 200, &report)
		var result evaluation.Result
		proxyOK(t, json.Unmarshal(report.Body, &result))
		if report.Version != version || strings.Contains(string(report.Body), "not-for-the-report") || !reflect.DeepEqual(result.Assertions, []evaluation.RecordCheck{original}) {
			t.Fatalf("report %s lost the frozen decision or exposed private output: %+v", version, result.Assertions)
		}
	}
	if startsA.Load() != 1 || startsB.Load() != 1 {
		t.Fatal("unexpected remote execution during recovery or re-evaluation")
	}
	run(freeze(second), "test:beta-new", b.Model.Assertion, "passed", "required_records_present")
	if startsA.Load() != 1 || startsB.Load() != 2 {
		t.Fatal("new plan used the wrong target")
	}
}
