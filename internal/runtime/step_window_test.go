package runtime

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type windowStore struct {
	TrafficStore
	writes []persistence.StepWindow
	err    error
}

func (s *windowStore) RecordStepWindow(_ context.Context, _, _ string, w persistence.StepWindow) error {
	s.writes = append(s.writes, w)
	return s.err
}

func TestStepWindow(t *testing.T) {
	store := &windowStore{}
	r := TrafficRuntime{Store: store}
	run := persistence.AcceptedRun{RunID: "r", Deadline: time.Now().Add(time.Minute).Truncate(time.Microsecond)}
	plan := planner.Execution{Steps: []planner.ExecutionStep{
		{ID: "first", BudgetMS: 90000},
		{ID: "peer", BudgetMS: 1},
		{ID: "child", BudgetMS: 1000, Dependencies: []scenario.Dependency{{Step: "first", Gate: scenario.AfterSuccess}}},
	}}
	finished := map[string]persistence.TrafficCompletion{}
	windows := stepWindows{}
	qualify := func(id string) error {
		return r.qualifySteps(t.Context(), run, plan, finished, windows, id, newModelAllowance(plan), nil)
	}
	store.err = persistence.ErrExecutionWriteUnknown
	if err := qualify("first"); !errors.Is(err, store.err) || len(windows) != 0 || len(store.writes) != 2 || !reflect.DeepEqual(store.writes[0], store.writes[1]) {
		t.Fatalf("unknown write allowed dispatch or changed window: %v", err)
	}
	store = &windowStore{}
	r.Store = store
	if err := qualify("first"); err != nil {
		t.Fatal(err)
	}
	peer := windows["peer"]
	if len(windows) != 2 || peer.Eligible.IsZero() || peer.Eligible != windows["first"].Eligible || !windows["first"].Deadline.Equal(run.Deadline) || peer.Deadline.Sub(peer.Eligible) != time.Millisecond {
		t.Fatalf("invalid initial windows %+v", windows)
	}
	time.Sleep(time.Until(peer.Deadline) + time.Millisecond)
	finished["first"] = persistence.TrafficCompletion{}
	if err := qualify("peer"); err != nil {
		t.Fatal(err)
	}
	if len(store.writes) != 3 || !reflect.DeepEqual(windows["peer"], peer) || windows["child"].Eligible.Before(peer.Deadline) {
		t.Fatal("waiting renewed budget or released child early")
	}
	var worker stepResult
	result := &worker.completion
	if err := r.executeTrafficStep(t.Context(), stepExecution{run: run, step: plan.Steps[1], worker: &worker, deadline: peer.Deadline}); err != nil || !result.Skipped || result.FailureCode != "deadline_exceeded" || result.AttemptID != "" {
		t.Fatalf("expired before handoff: %+v %v", result, err)
	}
	for _, gate := range []scenario.Gate{scenario.WhenReady, scenario.WhileRunning} {
		plan.Steps[2].Dependencies[0].Gate = gate
		if _, _, blocked := trafficInputs(plan.Steps[2], finished, nil); !blocked {
			t.Fatalf("terminal result satisfied %s", gate)
		}
	}
}
