package main

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

type pausedCompletions struct {
	persistence.Runs
	arrived chan string
	waits   map[string]chan struct{}
}

// CompleteTrafficStep waits for the test to release the selected completion.
func (s pausedCompletions) CompleteTrafficStep(ctx context.Context, c persistence.TrafficCompletion) error {
	select {
	case s.arrived <- c.StepKey:
	case <-ctx.Done():
		return ctx.Err()
	}
	if wait := s.waits[c.StepKey]; wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.Runs.CompleteTrafficStep(ctx, c)
}

func TestIndependentStepsCommitBeforeDependents(t *testing.T) {
	var calls admissionCalls
	settings := admissionTaskSettings(t, &calls)
	_, db, err := configureService(t.Context(), settings, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	runs := persistence.Runs{DB: db}
	gate := &runtime.AdmissionGate{}
	if _, err := gate.Refresh(t.Context(), runs); err != nil {
		t.Fatal(err)
	}
	directory, err := taskCatalog(t, "tools-default")()
	proxyOK(t, err)
	recovery := &startupRecovery{directory: directory}
	service, _, stop, err := assembleRecording(t.Context(), runs, gate, settings, recovery)
	if err != nil {
		t.Fatal(err)
	}
	if service == nil || stop == nil {
		t.Fatal("HTTP task service not assembled")
	}
	stop = sync.OnceFunc(stop)
	defer stop()
	paused := pausedCompletions{runs, make(chan string, 4), map[string]chan struct{}{"slow": make(chan struct{}), "fast": make(chan struct{})}}
	releaseSlow := sync.OnceFunc(func() { close(paused.waits["slow"]) })
	releaseFast := sync.OnceFunc(func() { close(paused.waits["fast"]) })
	defer releaseSlow()
	defer releaseFast()
	service.(*runtime.TrafficRuntime).Store = paused
	mux := http.NewServeMux()
	if err := transport.RegisterScenarios(mux, persistence.Scenarios{DB: db}, false); err != nil {
		t.Fatal(err)
	}
	if err := recovery.installPreview(mux, db, settings, nil, true); err != nil {
		t.Fatal(err)
	}
	transport.RegisterRunSubmission(mux, service, false)
	plan, alt := previewParallelSteps(t, mux)
	if calls.total.Load() != 0 {
		t.Fatal("preview started a task")
	}
	runID := concurrentTaskSubmission(t, mux, plan)
	checkParallelFrontier(t, paused, &calls, runID, releaseFast, releaseSlow)
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		page, err := runs.Timeline(t.Context(), runID, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		if page.Snapshot.Released == nil {
			continue
		}
		if page.Snapshot.Status != "completed" || calls.starts.Load() != 3 {
			t.Fatalf("unexpected run %s starts=%d", page.Snapshot.Status, calls.starts.Load())
		}
		checkParallelCommitOrder(t, runs, runID)
		stop()
		reopened, rd, err := configureWithCatalog(t.Context(), settings, false, taskCatalog(t, "tools-replaced"))
		proxyOK(t, err)
		defer rd.Close()
		defer reopened.(*serviceWithShutdown).Shutdown()
		checkToolHistory(t, reopened, plan.ID, runID, alt)
		if calls.starts.Load() != 3 {
			t.Fatal("restart or read started a task")
		}
		return
	}
	t.Fatal("run not released")
}

type stepTool struct {
	Step     string `json:"step_key"`
	Provider contract.Ref
	Basis    string
}

func checkStepTools(t *testing.T, steps []stepTool, alt contract.Ref) {
	t.Helper()
	original := contract.Ref{ID: "http-task", Version: "v1"}
	want := map[string]stepTool{"slow": {"slow", original, "default"}, "fast": {"fast", alt, "explicit"}, "child": {"child", original, "default"}}
	for _, s := range steps {
		if expected, ok := want[s.Step]; !ok || expected != s {
			t.Fatalf("unexpected tool selection %+v, expected %+v", s, expected)
		}
		delete(want, s.Step)
	}
	if len(want) > 0 {
		t.Fatalf("missing tool selections: %+v", want)
	}
}
func checkToolHistory(t *testing.T, h http.Handler, planID, runID string, alt contract.Ref) {
	t.Helper()
	var snapshot struct {
		Version string `json:"event_stream_version"`
	}
	path := "runs/" + runID
	replayCall(t, h, path, "", nil, 200, &snapshot)
	var page struct {
		Events []struct {
			Step string `json:"step_key"`
			Kind string
			Tool contract.Ref
		}
	}
	replayCall(t, h, path+"/events?after_seq=0&event_stream_version="+snapshot.Version, "", nil, 200, &page)
	counts := map[string]int{}
	for _, e := range page.Events {
		if e.Kind != "execution_call_recorded" && e.Kind != "execution_receipt_recorded" {
			continue
		}
		want := contract.Ref{ID: "http-task", Version: "v1"}
		if e.Step == "fast" {
			want = alt
		}
		if e.Tool != want {
			t.Fatalf("event tool changed: %+v", e)
		}
		counts[e.Step+e.Kind]++
	}
	for _, step := range []string{"slow", "fast", "child"} {
		calls := counts[step+"execution_call_recorded"]
		if calls < 2 || calls != counts[step+"execution_receipt_recorded"] {
			t.Fatal(counts)
		}
	}
	var plan struct{ Steps []stepTool }
	replayCall(t, h, "plans/"+planID, "", nil, 200, &plan)
	checkStepTools(t, plan.Steps, alt)
}

func previewParallelSteps(t *testing.T, mux http.Handler) (planner.PlanRef, contract.Ref) {
	t.Helper()
	step := func(key string) map[string]any {
		return map[string]any{"id": key, "target": "fixture", "capability": capability.HTTPTaskRef, "parameters": map[string]int{"timeoutSeconds": 10}}
	}
	fast := step("fast")
	alt := contract.Ref{ID: "alternative", Version: "v2"}
	fast["provider"] = alt
	child := step("child")
	child["dependencies"] = []map[string]string{{"step": "fast", "gate": "after_success"}}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, mux, "scenarios", "", map[string]any{"project_id": "shop", "name": "parallel", "steps": []any{step("slow"), child, fast}}, 201, &scene)
	var plan struct {
		planner.PlanRef
		Bindings []stepTool
	}
	replayCall(t, mux, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	checkStepTools(t, plan.Bindings, alt)
	return plan.PlanRef, alt
}

func checkParallelFrontier(t *testing.T, paused pausedCompletions, calls *admissionCalls, runID string, releaseFast, releaseSlow func()) {
	t.Helper()
	db := paused.DB
	next := func() string {
		t.Helper()
		select {
		case step := <-paused.arrived:
			return step
		case <-time.After(3 * time.Second):
			t.Fatalf("step blocked, starts=%d", calls.starts.Load())
			return ""
		}
	}
	first, second := next(), next()
	if first == second || paused.waits[first] == nil || paused.waits[second] == nil || calls.starts.Load() != 2 {
		t.Fatalf("unexpected frontier %s %s", first, second)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM step_runs WHERE run_id=$1 AND step_key='child' AND schedulable_at IS NOT NULL", runID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("child qualified before commit: %d %v", count, err)
	}
	releaseFast()
	if got := next(); got != "child" {
		t.Fatalf("unexpected dependent %s", got)
	}
	releaseSlow()
}

func checkParallelCommitOrder(t *testing.T, runs persistence.Runs, runID string) {
	t.Helper()
	db := runs.DB
	var ordered bool
	if err := db.QueryRow(`SELECT
 max(seq) FILTER(WHERE kind='step_finished' AND step_key='fast') =
 max((payload#>>'{prerequisites,0,event_seq}')::bigint) FILTER(WHERE kind='step_schedulable' AND step_key='child'
 AND payload#>>'{prerequisites,0,condition}'='after_success' AND payload#>>'{prerequisites,0,status}'='succeeded')
 AND max(seq) FILTER(WHERE kind='step_finished' AND step_key='fast') <
 min(seq) FILTER(WHERE kind='step_schedulable' AND step_key='child')
 AND max(seq) FILTER(WHERE kind='start_intent_recorded' AND step_key='child') <
 min(seq) FILTER(WHERE kind='step_finished' AND step_key='slow')
 FROM run_events WHERE run_id=$1`, runID).Scan(&ordered); err != nil || !ordered {
		t.Fatalf("incorrect commit ordering %v", err)
	}
}
