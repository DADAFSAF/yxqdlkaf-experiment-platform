package main

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	var starts atomic.Int32
	settings := harnessTestSettings(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var id string
		switch r.Method {
		case http.MethodPost:
			id = fmt.Sprintf("%032x", starts.Add(1))
			w.WriteHeader(http.StatusAccepted)
		case http.MethodGet:
			id = r.URL.Path[len("/v1/tasks/"):]
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"run_id":"%s","status":"succeeded"}`, id)
	}))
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
	service, _, stop, err := assembleRecording(t.Context(), runs, gate, settings, &startupRecovery{})
	if err != nil {
		t.Fatal(err)
	}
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
	if err := installPreview(mux, db, settings); err != nil {
		t.Fatal(err)
	}
	transport.RegisterRunSubmission(mux, service, false)
	step := func(key string) map[string]any {
		return map[string]any{"id": key, "target": "fixture", "capability": contract.Ref{ID: "agent.harness.task", Version: "v1"}, "parameters": map[string]int{"timeoutSeconds": 10}}
	}
	child := step("child")
	child["dependencies"] = []map[string]string{{"step": "fast", "gate": "after_success"}}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, mux, "scenarios", "", map[string]any{"project_id": "shop", "name": "parallel", "steps": []any{step("slow"), child, step("fast")}}, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, mux, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, mux, "runs", "test:parallel", persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}, 202, &run)
	next := func() string {
		t.Helper()
		select {
		case step := <-paused.arrived:
			return step
		case <-time.After(3 * time.Second):
			t.Fatalf("step blocked, starts=%d", starts.Load())
			return ""
		}
	}
	first, second := next(), next()
	if first == second || paused.waits[first] == nil || paused.waits[second] == nil || starts.Load() != 2 {
		t.Fatalf("unexpected frontier %s %s", first, second)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM step_runs WHERE run_id=$1 AND step_key='child' AND schedulable_at IS NOT NULL", run.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("child qualified before commit: %d %v", count, err)
	}
	releaseFast()
	if got := next(); got != "child" {
		t.Fatalf("unexpected dependent %s", got)
	}
	releaseSlow()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		page, err := runs.Timeline(t.Context(), run.ID, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		if page.Snapshot.Released == nil {
			continue
		}
		if page.Snapshot.Status != "completed" || starts.Load() != 3 {
			t.Fatalf("unexpected run %s starts=%d", page.Snapshot.Status, starts.Load())
		}
		var ordered bool
		if err := db.QueryRow(`SELECT
 max(seq) FILTER(WHERE kind='step_finished' AND step_key='fast') =
 max((payload#>>'{prerequisites,0,event_seq}')::bigint) FILTER(WHERE kind='step_schedulable' AND step_key='child'
 AND payload#>>'{prerequisites,0,condition}'='after_success' AND payload#>>'{prerequisites,0,status}'='succeeded')
 AND max(seq) FILTER(WHERE kind='step_finished' AND step_key='fast') <
 min(seq) FILTER(WHERE kind='step_schedulable' AND step_key='child')
 AND max(seq) FILTER(WHERE kind='start_intent_recorded' AND step_key='child') <
 min(seq) FILTER(WHERE kind='step_finished' AND step_key='slow')
 FROM run_events WHERE run_id=$1`, run.ID).Scan(&ordered); err != nil || !ordered {
			t.Fatalf("incorrect commit ordering %v", err)
		}
		return
	}
	t.Fatal("run not released")
}
