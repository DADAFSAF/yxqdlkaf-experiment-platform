package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestOrderContextPair(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile("testdata/order-context-v1/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	}
	var rule contract.RecordAssertion
	if err := json.Unmarshal(read("assertion"), &rule); err != nil || !rule.Valid() {
		t.Fatalf("invalid assertion: %v", err)
	}
	sceneData := read("scenario")
	digest := contract.RecordDigest(read("sources"))
	var old scenario.Definition
	proxyOK(t, json.Unmarshal(sceneData, &old))
	if len(old.Steps) != 2 || old.ModelBudget == nil || len(old.ModelBudget.Pairs) != 1 || len(rule.Required) < 5 {
		t.Fatal("bad archived fixture")
	}
	ids := []string{"base-task", "guided-task"}
	var starts atomic.Int32
	settings := remoteTestSettings(t, orderTaskService(t, old, rule, digest, ids, &starts))
	preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
	proxyOK(t, err)
	template := preview.HTTPTasks[0]
	preview.HTTPTasks = nil
	active := old
	active.Steps = append([]scenario.Step(nil), old.Steps...)
	active.ModelBudget = nil
	for i, s := range old.Steps {
		target := template
		target.ID = s.ID
		target.ProjectID = old.ProjectID
		proxyOK(t, json.Unmarshal(s.Parameters["input"], &target.Arguments))
		target.Evidence = map[string]string{"trace": "trace", "calls": "calls", "execution_ms": "execution_ms", "model_calls": "model_calls"}
		preview.HTTPTasks = append(preview.HTTPTasks, target)
		active.Steps[i] = scenario.Step{ID: s.ID, Capability: capability.HTTPTaskRef, Target: target.ID, Dependencies: s.Dependencies}
	}
	settings.PreviewBindingsPath = replayConfig(t, preview)
	h, db := replayService(t, settings)
	replayCall(t, h, "scenarios", "", json.RawMessage(sceneData), 422, nil)
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, h, "scenarios", "", active, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", "test:order", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	current := awaitReplay(t, h, run.ID)
	if current.RunStatus != "completed" || starts.Load() != 2 || len(current.Remote) != 2 || len(current.Comparisons) != 0 {
		t.Fatalf("unexpected HTTP report %+v", current)
	}
	legacy := archivedComparison(t, old, rule, ids, current)
	report := publishArchivedComparison(t, h, db, plan.ID, legacy)
	if len(report.Comparisons) != 1 || len(report.Assertions) != 2 || starts.Load() != 2 {
		t.Fatalf("unexpected report %+v", report)
	}
	if len(report.Remote) != 2 {
		t.Fatal("missing remote tasks")
	}
	for _, task := range report.Remote {
		want := map[string]string{ids[0]: strings.Repeat("c", 32), ids[1]: strings.Repeat("d", 32)}[task.TaskID]
		if want == "" || task.Facts == nil || task.Facts.TraceID != want {
			t.Fatalf("incorrect task trace %+v", task)
		}
	}
	g := report.Comparisons[0]
	if g.Comparable != 1 || g.A.Failed != 1 || g.B.Passed != 1 || g.Delta == nil || *g.Delta != 1 || len(g.Pairs) != 1 || g.Pairs[0].A.TaskID != ids[0] || g.Pairs[0].B.TaskID != ids[1] || g.A.ModelCalls.Sum != 1 || g.B.ModelCalls.Sum != 2 || g.A.ExecutionMS.Sum != 100 || g.B.ExecutionMS.Sum != 101 {
		t.Fatalf("unexpected comparison %+v", g)
	}
}

func orderTaskService(t *testing.T, old scenario.Definition, rule contract.RecordAssertion, digest string, ids []string, starts *atomic.Int32) http.Handler {
	t.Helper()
	var firstReturned atomic.Bool
	var requests [2]atomic.Value
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" && r.URL.Path == "/v1/tasks" {
			n := starts.Add(1)
			if n > 2 || n == 2 && !firstReturned.Load() {
				t.Error("unexpected submission order")
				http.Error(w, "order", 400)
				return
			}
			raw, err := io.ReadAll(r.Body)
			var payload struct{ Request, Context, Task string }
			var expected struct{ Context, Task string }
			inputOK := json.Unmarshal(old.Steps[n-1].Parameters["input"], &expected) == nil
			if err != nil || json.Unmarshal(raw, &payload) != nil || payload.Request == "" || payload.Request != r.Header.Get("Idempotency-Key") ||
				!bytes.Contains(raw, []byte(digest)) || bytes.Contains(raw, []byte("lockStock")) || !inputOK || payload.Context == "" || payload.Context != expected.Context || payload.Task != expected.Task {
				t.Error("wrong request, source, context or leaked answer")
			}
			requests[n-1].Store(payload.Request)
			w.WriteHeader(202)
			_ = json.NewEncoder(w).Encode(map[string]string{"job": ids[n-1], "request": payload.Request})
			return
		}
		for i, id := range ids {
			if r.Method != "GET" || r.URL.Path != "/v1/tasks/"+id {
				continue
			}
			calls := append([]string(nil), rule.Required...)
			if i == 0 {
				calls[3], calls[4] = calls[4], calls[3]
				firstReturned.Store(true)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"job": id, "request": requests[i].Load(), "status": "succeeded", "released": true,
				"trace": strings.Repeat([]string{"c", "d"}[i], 32), "execution_ms": 100 + i, "model_calls": 1 + i, "calls": calls})
			return
		}
		t.Error("unexpected task call")
		http.NotFound(w, r)
	})
}

func archivedComparison(t *testing.T, old scenario.Definition, rule contract.RecordAssertion, ids []string, current evaluation.Result) evaluation.Result {
	t.Helper()
	// A separate archived Run exercises the old scoring format. The generic
	// HTTP adapter only collects evidence, it never issues a Harness verdict.
	legacy := evaluation.Result{RunStatus: "completed", Reason: "archived", ThroughSeq: 1}
	steps := map[string]planner.ExecutionStep{}
	attempts := map[string]string{}
	for i, s := range old.Steps {
		remote := current.Remote[i]
		if remote.Step != s.ID || remote.AttemptID == "" || remote.OperationID != ids[i] || remote.TaskID != "" || remote.Facts == nil || remote.Facts.Evidence == nil {
			t.Fatalf("wrong remote result %+v", remote)
		}
		observed := *remote.Facts.Evidence
		var calls []string
		var facts contract.RemoteFacts
		proxyOK(t, json.Unmarshal(observed["calls"], &calls))
		proxyOK(t, json.Unmarshal(observed["trace"], &facts.TraceID))
		proxyOK(t, json.Unmarshal(observed["execution_ms"], &facts.ExecutionMS))
		proxyOK(t, json.Unmarshal(observed["model_calls"], &facts.ModelCalls))
		facts.Records = &contract.RecordEvidence{Status: "available", Digest: contract.RecordDigest(observed["calls"])}
		for _, c := range calls {
			facts.Records.Fingerprints = append(facts.Records.Fingerprints, contract.RecordDigest([]byte(c)))
		}
		steps[s.ID] = planner.ExecutionStep{ID: s.ID, Binding: planner.ExecutionBinding{Comparison: &contract.ComparisonProfile{Model: "model-v1", Tools: "tools-v1", Environment: "source-v1", ContextField: "context"}}, Parameters: map[string]planner.FrozenParameter{"input": {Value: s.Parameters["input"]}}}
		attempts[s.ID] = remote.AttemptID
		legacy.Assertions = append(legacy.Assertions, evaluation.RecordCheck{Step: s.ID, AttemptID: remote.AttemptID, Rule: rule})
		legacy.Remote = append(legacy.Remote, evaluation.RemoteObservation{Step: s.ID, TaskID: remote.OperationID, AttemptID: remote.AttemptID, Status: remote.Status, Facts: &facts})
	}
	legacy.Comparisons = evaluation.FreezeComparisons(old.ModelBudget.Pairs, steps, attempts)
	return legacy
}

func publishArchivedComparison(t *testing.T, h http.Handler, db *sql.DB, planID string, legacy evaluation.Result) evaluation.Result {
	t.Helper()
	fixed, err := json.Marshal(legacy)
	proxyOK(t, err)
	ctx := t.Context()
	_, err = db.ExecContext(ctx, `INSERT INTO runs(run_id,plan_id,status,accepted_at,run_deadline_at,artifact_retention_ms,finished_at,slot_released_at,cleanup)
 VALUES('archived',$1,'completed',now(),now()+interval '1 minute',1000,now(),now(),'{"reclaimed":true}')`, planID)
	proxyOK(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,kind,occurred_at,observed_at,payload)
 SELECT run_id,1,'run_finished',finished_at,finished_at,'{"status":"completed","evaluation_id":"archived-initial"}' FROM runs WHERE run_id='archived';
 UPDATE runs SET outcome_event_seq=1 WHERE run_id='archived'`)
	proxyOK(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO evaluations(evaluation_id,run_id,rule_version,state,initial,fixed_inputs,evidence_refs,created_at)
 VALUES('archived-initial','archived',$1,'pending',true,$2,'[]',now())`, evaluation.HarnessRule, string(fixed))
	proxyOK(t, err)
	return awaitReplay(t, h, "archived")
}
