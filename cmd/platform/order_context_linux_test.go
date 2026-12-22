package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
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
	var starts atomic.Int32
	var firstReturned atomic.Bool
	ids := []string{remoteTaskID, strings.Repeat("b", 32)}
	settings := harnessTestSettings(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" && r.URL.Path == "/v1/tasks" {
			n := starts.Add(1)
			if n > 2 || n == 2 && !firstReturned.Load() {
				t.Error("unexpected submission order")
				http.Error(w, "order", 400)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			if !bytes.Contains(raw, []byte(digest)) || bytes.Contains(raw, []byte("lockStock")) {
				t.Error("wrong source or leaked answer")
			}
			w.WriteHeader(202)
			_ = json.NewEncoder(w).Encode(map[string]string{"run_id": ids[n-1], "status": "running"})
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
			_ = json.NewEncoder(w).Encode(map[string]any{"run_id": id, "trace": map[string]string{"trace_id": strings.Repeat([]string{"c", "d"}[i], 32)}, "status": "succeeded", "result": map[string]any{
				"worker_exit_confirmed": true, "remote_execution_state": "confirmed", "execution_ms": 100 + i, "real_model_calls": 1 + i, "mcp_calls": 0,
				"domain_result": map[string]any{"schema_version": rule.Schema, "business": map[string]any{"owner": id, "calls": calls}},
			}})
			return
		}
		http.NotFound(w, r)
	}))
	preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	target := &preview.Harness.Targets[0]
	target.ID = "order-reader"
	target.ProjectID = "tlmall"
	target.ExecutionMode = "investigate"
	target.Budget = map[string]int{"model_calls": 4}
	target.Comparison = &contract.ComparisonProfile{Model: "model-v1", Tools: "tools-v1", Environment: "source-v1", ContextField: "context"}
	target.InputFields = map[string]string{"task": "string", "context": "string", "source_version": "string"}
	target.RecordAssertion = &rule
	settings.PreviewBindingsPath = replayConfig(t, preview)
	h, _ := replayService(t, settings)
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, h, "scenarios", "", json.RawMessage(sceneData), 201, &scene)
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", "test:order", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	report := awaitReplay(t, h, run.ID)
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
