package runtime

import (
	"testing"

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
