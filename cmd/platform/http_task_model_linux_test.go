package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestHTTPTaskModelPair(t *testing.T) {
	for _, mode := range []string{"score", "missing", "failed", "insufficient", "wrong_owner", "same_context", "usage_before_release"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			jobs := map[string]string{}
			released := false
			pendingObserved := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if r.Method == "POST" && r.URL.Path == "/jobs" {
					var body map[string]any
					id := r.Header.Get("Idempotency-Key")
					if json.NewDecoder(r.Body).Decode(&body) != nil || id == "" || body["request"] != id || body["model_calls"] != float64(2) || len(body) != 4 {
						t.Error("invalid model request or leaked assertion")
						w.WriteHeader(400)
						return
					}
					input, ok := body["input"].(map[string]any)
					if !ok || input["prompt"] != "fixed" {
						t.Error("wrong input")
						w.WriteHeader(400)
						return
					}
					if len(jobs) > 0 && !released {
						t.Error("B started before A was released")
					}
					jobs[id] = input["context"].(string)
					json.NewEncoder(w).Encode(map[string]any{"job": id})
					return
				}
				id := strings.TrimPrefix(r.URL.Path, "/jobs/")
				ctx, ok := jobs[id]
				if !ok || r.Method != "GET" {
					w.WriteHeader(400)
					return
				}
				state := "OK"
				rows := []string{"second", "first"}
				owner := id
				if ctx == "A" {
					if mode == "usage_before_release" && !pendingObserved {
						pendingObserved = true
						json.NewEncoder(w).Encode(map[string]any{"job": id, "state": state, "usage_complete": true, "real_model_calls": 2})
						return
					}
					released = true
					if mode == "failed" {
						state = "FAIL"
					}
				} else {
					rows = []string{"first", "second"}
					if mode == "wrong_owner" {
						owner = "another"
					}
				}
				response := map[string]any{"job": id, "state": state, "released": true, "execution_ms": 12, "real_model_calls": 1, "usage_complete": mode != "missing" || ctx != "A", "total_tokens": 14, "cost_usd_micros": 0,
					"result": map[string]any{"schema_version": "sample/1", "business": map[string]any{"owner": owner, "steps": rows, "private": "never-store"}, "passed": true}}
				json.NewEncoder(w).Encode(response)
			}))
			defer srv.Close()
			task := config.HTTPTask{Registration: config.Registration{Authority: "test", ID: "target", Revision: "1"}, ProjectID: "project", Origin: srv.URL, Start: "/jobs", Inspect: "/jobs/{handle}", RequestKey: "request", TimeoutKey: "ttl", Handle: "job", Status: "state", Released: "released", States: map[string]string{"OK": "succeeded", "BUSY": "running", "FAIL": "failed"},
				Model: &config.TaskModel{Calls: 2, InputFields: map[string]string{"prompt": "string", "context": "string"}, Comparison: contract.ComparisonProfile{Model: "m1", Tools: "t1", Environment: "e1", ContextField: "context"}, Assertion: contract.RecordAssertion{Version: contract.ExactSequenceV1, Schema: "sample/1", Field: "steps", SourceField: "owner", Required: []string{"first", "second"}}}}
			settings := config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, config.PreviewSettings{HTTPTasks: []config.HTTPTask{task}})}
			h, _ := replayService(t, settings)
			var entry struct {
				Targets []struct {
					Target string
					Calls  int `json:"model_calls"`
				} `json:"model_targets"`
			}
			replayCall(t, h, "capabilities/task.http.execute/versions/v1", "", nil, 200, &entry)
			if len(entry.Targets) != 1 || entry.Targets[0].Target != "target" || entry.Targets[0].Calls != 2 {
				t.Fatalf("missing scoring route: %+v", entry)
			}
			step := func(id, context string) map[string]any {
				return map[string]any{"id": id, "target": "target", "capability": capability.HTTPTaskRef, "parameters": map[string]any{"timeoutSeconds": 5, "input": map[string]string{"prompt": "fixed", "context": context}}}
			}
			a, b := step("a", "A"), step("b", "B")
			if mode == "same_context" {
				b = step("b", "A")
			}
			b["dependencies"] = []map[string]string{{"step": "a", "gate": "after_terminal"}}
			budget := planner.ModelBudget{Limit: 4, Pairs: []planner.ModelPair{{A: "a", B: "b", Task: &contract.Ref{ID: "fixed", Version: "v1"}, Repeat: 1}}}
			if mode == "insufficient" {
				budget.Limit = 3
			}
			var scene struct{ Configuration struct{ Ref contract.Ref } }
			replayCall(t, h, "scenarios", "", map[string]any{"project_id": "project", "name": "model", "steps": []any{a, b}, "model_budget": budget}, 201, &scene)
			var plan planner.PlanRef
			replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
			body := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
			var run, again struct {
				ID string `json:"run_id"`
			}
			replayCall(t, h, "runs", "test:model", body, 202, &run)
			replayCall(t, h, "runs", "test:model", body, 202, &again)
			if run.ID == "" || run != again {
				t.Fatal("duplicate submission")
			}
			report := awaitReplay(t, h, run.ID)
			mu.Lock()
			defer mu.Unlock()
			if len(report.Comparisons) != 1 || report.ModelUsage == nil || len(report.Assertions) != 2 {
				t.Fatalf("incomplete report %+v", report)
			}
			g := report.Comparisons[0]
			if mode == "insufficient" {
				if len(jobs) != 0 || g.Comparable != 0 || report.ModelUsage.Skipped != 2 {
					t.Fatalf("unfunded pair %+v", report)
				}
				return
			}
			if mode == "usage_before_release" && (!pendingObserved || !released) {
				t.Fatal("model usage substituted for a separate release confirmation")
			}
			if len(jobs) != 2 || len(report.Remote) != 2 {
				t.Fatalf("wrong submissions: %d %+v", len(jobs), report)
			}
			if mode == "failed" || mode == "wrong_owner" || mode == "same_context" {
				if g.Comparable != 0 || g.Excluded != 1 || g.Delta != nil {
					t.Fatalf("false comparison %+v", g)
				}
				return
			}
			if g.Comparable != 1 || g.A.Failed != 1 || g.B.Passed != 1 || g.Delta == nil || *g.Delta != 1 || g.Pairs[0].A.OperationID == "" || g.Pairs[0].B.OperationID == "" {
				t.Fatalf("bad assessment %+v", report)
			}
			u := report.ModelUsage
			if mode == "missing" {
				if u.Confirmed != 1 || u.Held != 2 || u.UnmeasuredTasks != 1 || g.A.ModelCalls.Known != 0 {
					t.Fatalf("unknown usage %+v", u)
				}
			} else if u.Confirmed != 2 || u.Held != 0 {
				t.Fatalf("wrong usage %+v", u)
			}
			for _, r := range report.Remote {
				f := r.Facts
				if mode == "missing" && r.Step == "a" {
					if f.TotalTokens != nil || f.CostUSDMicros != nil {
						t.Fatal("partial usage")
					}
				} else if f.TotalTokens == nil || *f.TotalTokens != 14 || f.CostUSDMicros == nil || *f.CostUSDMicros != 0 {
					t.Fatal("lost complete usage")
				}
			}
		})
	}
}
