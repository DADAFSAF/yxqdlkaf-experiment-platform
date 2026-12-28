package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// Exercise the current HTTP contract directly, without synthesizing a legacy report.
func TestOrderModelPair(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile("testdata/order-context-v1/" + name + ".json")
		proxyOK(t, err)
		return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	}
	var scene scenario.Definition
	var rule contract.RecordAssertion
	proxyOK(t, json.Unmarshal(read("scenario"), &scene))
	proxyOK(t, json.Unmarshal(read("assertion"), &rule))
	if len(scene.Steps) != 2 || scene.ModelBudget == nil || len(scene.ModelBudget.Pairs) != 1 || !rule.Valid() || len(rule.Required) < 3 {
		t.Fatal("invalid paired fixture")
	}
	var inputs [2]map[string]string
	for i := range scene.Steps {
		step := &scene.Steps[i]
		step.Capability = capability.HTTPTaskRef
		proxyOK(t, json.Unmarshal(step.Parameters["input"], &inputs[i]))
	}
	if inputs[0]["task"] == "" || inputs[0]["task"] != inputs[1]["task"] || inputs[0]["source_version"] != contract.RecordDigest(read("sources")) || inputs[1]["source_version"] != inputs[0]["source_version"] || inputs[0]["context"] == inputs[1]["context"] {
		t.Fatal("the pair must vary only context")
	}
	var mu sync.Mutex
	var ids []string
	reads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" && r.URL.Path == "/jobs" {
			id := r.Header.Get("Idempotency-Key")
			var body struct {
				Request    string
				TTL        int
				ModelCalls int `json:"model_calls"`
				Input      map[string]string
			}
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			if len(ids) >= 2 || len(ids) != reads || id == "" || slices.Contains(ids, id) || dec.Decode(&body) != nil || body.Request != id || body.ModelCalls != 4 || !maps.Equal(body.Input, inputs[len(ids)]) {
				t.Error("unexpected task input, order or duplicate dispatch")
				w.WriteHeader(400)
				return
			}
			ids = append(ids, id)
			json.NewEncoder(w).Encode(map[string]string{"job": id})
			return
		}
		if r.Method != "GET" || reads >= len(ids) || r.URL.Path != "/jobs/"+ids[reads] {
			t.Error("unexpected task query")
			w.WriteHeader(400)
			return
		}
		i := reads
		reads++
		calls := slices.Clone(rule.Required)
		if i == 0 {
			calls[1], calls[2] = calls[2], calls[1]
		}
		json.NewEncoder(w).Encode(map[string]any{"job": ids[i], "state": "OK", "released": true, "usage_complete": true,
			"trace_id": strings.Repeat([]string{"c", "d"}[i], 32), "execution_ms": 100 + i, "real_model_calls": 1 + i, "total_tokens": 51 + i, "cost_usd_micros": 201 + i,
			"result": map[string]any{"schema_version": rule.Schema, "passed": true, "business": map[string]any{rule.SourceField: ids[i], rule.Field: calls}}})
	}))
	t.Cleanup(srv.Close)
	task := config.HTTPTask{Registration: config.Registration{Authority: "test", ID: scene.Steps[0].Target, Revision: "1"}, ProjectID: scene.ProjectID, Origin: srv.URL, Start: "/jobs", Inspect: "/jobs/{handle}", RequestKey: "request", TimeoutKey: "ttl", Handle: "job", Status: "state", Released: "released", States: map[string]string{"OK": "succeeded", "BUSY": "running", "FAIL": "failed"},
		Model: &config.TaskModel{Calls: 4, InputFields: map[string]string{"context": "string", "task": "string", "source_version": "string"}, Comparison: contract.ComparisonProfile{Model: "model", Tools: "readonly", Environment: "isolated", ContextField: "context"}, Assertion: rule}}
	h, db := replayService(t, config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, config.PreviewSettings{HTTPTasks: []config.HTTPTask{task}})})
	var saved scenario.Version
	replayCall(t, h, "scenarios", "", scene, 201, &saved)
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": saved.Definition.Ref.ID, "scenario_version": saved.Definition.Ref.Version}, 201, &plan)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", "test:fixed-pair", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	report := awaitReplay(t, h, run.ID)
	if len(report.Comparisons) != 1 || len(report.Assertions) != 2 || len(report.Remote) != 2 {
		t.Fatalf("incomplete pair: %+v", report)
	}
	g := report.Comparisons[0]
	if g.Comparable != 1 || g.Excluded != 0 || g.A.Failed != 1 || g.B.Passed != 1 || g.Delta == nil || *g.Delta != 1 || g.A.CostUSDMicros.Sum != 201 || g.B.CostUSDMicros.Sum != 202 || g.A.TotalTokens.Sum != 51 || g.B.TotalTokens.Sum != 52 {
		t.Fatalf("incorrect comparison: %+v", g)
	}
	var job persistence.EvaluationView
	path := "runs/" + run.ID
	replayCall(t, h, path+"/reevaluate", "test:fixed-recheck", map[string]string{"rule_version": evaluation.HTTPTaskRule}, 202, &job)
	waitEvaluation(t, db, job.ID, "completed")
	var revised struct{ Result evaluation.Result }
	replayCall(t, h, path+"/report?version=v2", "", nil, 200, &revised)
	mu.Lock()
	defer mu.Unlock()
	if len(ids) != 2 || reads != 2 || !reflect.DeepEqual(report.Comparisons, revised.Result.Comparisons) || !reflect.DeepEqual(report.Assertions, revised.Result.Assertions) {
		t.Fatal("reassessment dispatched tasks or changed the frozen pair")
	}
	for _, obs := range report.Remote {
		i := slices.Index(ids, obs.OperationID)
		if i < 0 || obs.Step != scene.Steps[i].ID || obs.Facts == nil || obs.Facts.TraceID != strings.Repeat([]string{"c", "d"}[i], 32) {
			t.Fatalf("unbound trace: %+v", obs)
		}
	}
}
