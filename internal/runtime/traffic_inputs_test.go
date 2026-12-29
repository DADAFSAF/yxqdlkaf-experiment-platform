package runtime

import (
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestTrafficInputsWaitForDurableProducerAndRequireSuccessfulOutput(t *testing.T) {
	step := planner.ExecutionStep{Inputs: map[string]scenario.Source{"sample": {Step: "record", Output: "capture"}},
		Dependencies: []scenario.Dependency{{Step: "record", Gate: scenario.AfterTerminal}}}
	finished := map[string]persistence.TrafficCompletion{}
	if _, ready, _ := trafficInputs(step, finished, nil); ready {
		t.Fatal("consumer became ready before the producer finished")
	}
	file := contract.Ref{ID: "capture-id", Version: "3"}
	finished["record"] = persistence.TrafficCompletion{Output: file, Slot: "capture", FailureCode: "interrupted"}
	if _, ready, blocked := trafficInputs(step, finished, nil); !ready || !blocked {
		t.Fatal("failed producer output was released to the consumer")
	}
	finished["record"] = persistence.TrafficCompletion{Output: file, Slot: "capture"}
	if values, ready, blocked := trafficInputs(step, finished, nil); !ready || blocked || values["sample"] != file {
		t.Fatalf("expected the original published version, got %v", values)
	}
}

func trafficInputs(step planner.ExecutionStep, finished map[string]persistence.TrafficCompletion, observed map[string]bool) (map[string]contract.Ref, bool, bool) {
	d := decideDependencies(step, finished, observed)
	return d.inputs, !d.waiting, d.blockedBy != nil
}

func TestDependencyBlockerOverridesPending(t *testing.T) {
	done := map[string]persistence.TrafficCompletion{"failed": {AttemptID: "attempt", FailureCode: "deadline_exceeded"}}
	waiting := scenario.Dependency{Step: "pending", Gate: scenario.AfterSuccess}
	failed := scenario.Dependency{Step: "failed", Gate: scenario.AfterSuccess}
	for _, deps := range [][]scenario.Dependency{{waiting, failed}, {failed, waiting}} {
		d := decideDependencies(planner.ExecutionStep{Dependencies: deps}, done, nil)
		if d.waiting || d.blockedBy == nil || d.blockedBy.Step != "failed" || d.blockedBy.FailureCode != "deadline_exceeded" {
			t.Fatalf("lost failure: %+v", d)
		}
	}
	step := planner.ExecutionStep{Dependencies: []scenario.Dependency{waiting}, Inputs: map[string]scenario.Source{"a": {Step: "pending", Output: "first"}, "b": {Step: "failed", Output: "capture"}}}
	d := decideDependencies(step, done, nil)
	if d.waiting || d.blockedBy == nil || d.blockedBy.Input != "b" || d.blockedBy.Output != "capture" {
		t.Fatalf("missing output blocker: %+v", d)
	}
	step.Dependencies = []scenario.Dependency{{Step: "failed", Gate: scenario.AfterTerminal}}
	step.Inputs = nil
	d = decideDependencies(step, done, nil)
	if d.waiting || d.blockedBy != nil || len(d.basis) != 1 || d.basis[0].Status != "failed" {
		t.Fatal("terminal failure did not release ordered successor")
	}
}

func TestPartialDatasetWaitsForTerminalEvidence(t *testing.T) {
	step := planner.ExecutionStep{Inputs: map[string]scenario.Source{"left": {Step: "generate", Output: "dataset",
		Coverage: &contract.DatasetRequirement{MinRows: 2, RequiredKeys: []string{"B"}}}}}
	finished := map[string]persistence.TrafficCompletion{}
	step.Dependencies = []scenario.Dependency{{Step: "generate", Gate: scenario.AfterTerminal}}
	if _, ready, _ := trafficInputs(step, finished, map[string]bool{"generate": true}); ready {
		t.Fatal("readiness is not terminal evidence")
	}
	file := contract.Ref{ID: "batch", Version: "1"}
	finished["generate"] = persistence.TrafficCompletion{Output: file, Slot: "dataset", FailureCode: "generated_partial",
		Coverage: &contract.DatasetCoverage{Requested: 3, Reported: 3, Verified: 2, Keys: []string{"A", "B"}}}
	if values, ready, blocked := trafficInputs(step, finished, nil); !ready || blocked || values["left"] != file {
		t.Fatalf("valid partial dataset not released: %v", values)
	}
	step.Dependencies = nil
	if _, _, blocked := trafficInputs(step, finished, nil); !blocked {
		t.Fatal("partial result released without explicit terminal dependency")
	}
}

func TestBlockedDatasetExplainsOnlyVerifiedGaps(t *testing.T) {
	coverage := &contract.DatasetCoverage{Requested: 3, Verified: 2, Keys: []string{"A", "B"}}
	origin := persistence.TrafficCompletion{Slot: "dataset", Output: contract.Ref{ID: "file", Version: "2"},
		FailureCode: "generated_partial", Coverage: coverage}
	for _, tc := range []struct {
		name         string
		min          int
		key, failure string
		missing      int
	}{
		{"rows", 3, "A", "generated_partial", 0},
		{"keys", 2, "C", "generated_partial", 1},
		{"both", 3, "C", "generated_partial", 1},
		{"timeout", 3, "C", "deadline_exceeded", -1},
		{"interruption", 3, "C", "generation_interrupted", -1},
		{"invalid range", 0, "A", "generated_partial", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := origin
			prev.FailureCode = tc.failure
			requirement := &contract.DatasetRequirement{MinRows: tc.min, RequiredKeys: []string{tc.key}}
			step := planner.ExecutionStep{Dependencies: []scenario.Dependency{{Step: "seed", Gate: scenario.AfterTerminal}},
				Inputs: map[string]scenario.Source{"scope": {Step: "seed", Output: "dataset", Coverage: requirement}}}
			d := decideDependencies(step, map[string]persistence.TrafficCompletion{"seed": prev}, nil)
			b := d.blockedBy
			if d.waiting || b == nil || b.Input != "scope" || b.Coverage != nil || len(d.inputs) != 0 {
				t.Fatalf("expected a blocked input: %+v", d)
			}
			if tc.missing < 0 {
				if b.Shortfall != nil {
					t.Fatal("upstream failure or invalid requirement reported as a coverage gap")
				}
			} else if b.Shortfall == nil || *b.Shortfall != (contract.DatasetShortfall{MinRows: tc.min, Verified: 2, MissingKeys: tc.missing}) {
				t.Fatalf("incorrect gap: %+v", b.Shortfall)
			}
		})
	}
}

func TestDatasetFanoutIndependentCoverage(t *testing.T) {
	file := contract.Ref{ID: "batch", Version: "7"}
	generated := persistence.TrafficCompletion{RunID: "run", StepKey: "source", AttemptID: "a", Slot: "dataset",
		Output: file, FailureCode: "generated_partial", Coverage: &contract.DatasetCoverage{
			Requested: 10, Reported: 10, Verified: 7, Keys: []string{"a", "b", "c", "d", "e", "f", "g"}}}
	finished := map[string]persistence.TrafficCompletion{"source": generated}
	for _, tc := range []struct {
		id    string
		min   int
		key   string
		allow bool
	}{{"convert", 7, "g", true}, {"strict", 10, "a", false}, {"missing", 1, "h", false}, {"load", 3, "c", true}} {
		step := planner.ExecutionStep{ID: tc.id, Dependencies: []scenario.Dependency{{Step: "source", Gate: scenario.AfterTerminal}},
			Inputs: map[string]scenario.Source{"dataset": {Step: "source", Output: "dataset", Coverage: &contract.DatasetRequirement{MinRows: tc.min, RequiredKeys: []string{tc.key}}}}}
		d := decideDependencies(step, finished, nil)
		if d.waiting || (d.blockedBy == nil) != tc.allow || (d.inputs["dataset"] == file) != tc.allow {
			t.Fatalf("consumer %s: %+v", tc.id, d)
		}
		if tc.allow && (len(d.basis) != 2 || d.basis[1].Coverage.Verified != 7 || d.basis[1].AttemptID != "a" || *d.basis[1].File != file) {
			t.Fatalf("lost original output: %+v", d.basis)
		}
	}
}

func TestOutputFanoutIsRunScoped(t *testing.T) {
	run := persistence.AcceptedRun{RunID: "new", Deadline: time.Now().Add(time.Minute)}
	file := contract.Ref{ID: "immutable", Version: "7"}
	producer := persistence.TrafficCompletion{RunID: "new", StepKey: "source", AttemptID: "attempt", Slot: "capture", Output: file}
	plan := planner.Execution{}
	for _, id := range []string{"a", "b"} {
		plan.Steps = append(plan.Steps, planner.ExecutionStep{ID: id, BudgetMS: 1000, Inputs: map[string]scenario.Source{"sample": {Step: "source", Output: "capture"}}})
	}
	for _, change := range []func(*persistence.TrafficCompletion){
		func(c *persistence.TrafficCompletion) { c.RunID = "old" },
		func(c *persistence.TrafficCompletion) { c.StepKey = "other" },
		func(c *persistence.TrafficCompletion) { c.AttemptID = "" },
		nil,
	} {
		c := producer
		if change != nil {
			change(&c)
		}
		store := &windowStore{}
		r := TrafficRuntime{Store: store}
		windows := stepWindows{}
		err := r.qualifySteps(t.Context(), run, plan, map[string]persistence.TrafficCompletion{"source": c}, windows, "a", newModelAllowance(plan), nil)
		if change != nil {
			if !errors.Is(err, persistence.ErrReceiptConflict) || len(store.writes) != 0 {
				t.Fatalf("foreign result qualified: %v", err)
			}
			continue
		}
		if err != nil || len(windows) != 2 {
			t.Fatalf("fanout blocked: %v", err)
		}
		for _, w := range windows {
			if len(w.Prerequisites) != 1 || w.Prerequisites[0].AttemptID != "attempt" || w.Prerequisites[0].File == nil || *w.Prerequisites[0].File != file {
				t.Fatalf("incorrect source: %+v", w)
			}
		}
	}
}
