package runtime

import (
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestHarnessReadyEvidence(t *testing.T) {
	now := time.Now()
	intent := contract.OperationIntent{RunID: "run", StepKey: "a", OperationID: "op", AttemptID: "attempt", Deadline: now.Add(time.Minute)}
	call := originalControlCall(intent, "original", contract.ActionInspect, intent.Deadline)
	reply := DispatchOutcome{Stored: true, Fact: contract.ReceiptFact{Call: call.ExecutionCall(), ObservedAt: now, Delivery: contract.Dispatched, Snapshot: &contract.OperationSnapshot{RemoteStatus: "running"}}}
	if !harnessReady(reply, intent, "original") {
		t.Fatal("missing valid observation")
	}
	for name, change := range map[string]func(*DispatchOutcome){
		"uncommitted":   func(r *DispatchOutcome) { r.Stored = false },
		"wrong task":    func(r *DispatchOutcome) { r.Fact.Call.Handle = "other" },
		"wrong attempt": func(r *DispatchOutcome) { r.Fact.Call.AttemptID = "old" },
		"accepted":      func(r *DispatchOutcome) { r.Fact.Call.Action = contract.ActionStart },
		"queued":        func(r *DispatchOutcome) { r.Fact.Snapshot = &contract.OperationSnapshot{RemoteStatus: "queued"} },
		"late":          func(r *DispatchOutcome) { r.Fact.ObservedAt = intent.Deadline },
		"unknown":       func(r *DispatchOutcome) { r.Fact.Delivery = contract.DispatchUnknown },
		"failed":        func(r *DispatchOutcome) { r.Fact.ErrorCode = "deadline_exceeded" },
	} {
		candidate := reply
		change(&candidate)
		if harnessReady(candidate, intent, "original") {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestReadyGateKeepsSeparateSuccessAndInputConditions(t *testing.T) {
	finished := map[string]persistence.TrafficCompletion{}
	step := planner.ExecutionStep{Dependencies: []scenario.Dependency{{Step: "a", Gate: scenario.WhenReady}}}
	observed := map[string]bool{"a": true}
	if _, ready, blocked := trafficInputs(step, finished, observed); !ready || blocked {
		t.Fatal("confirmed readiness must allow a one-shot dependency")
	}
	step.Inputs = map[string]scenario.Source{"input": {Step: "a", Output: "out"}}
	if _, ready, _ := trafficInputs(step, finished, observed); ready {
		t.Fatal("readiness cannot supply missing data")
	}
	step.Inputs = nil
	finished["a"] = persistence.TrafficCompletion{FailureCode: "failed"}
	if _, ready, blocked := trafficInputs(step, finished, observed); !ready || blocked {
		t.Fatal("terminal result erased earlier readiness")
	}
	step.Dependencies[0].Gate = scenario.AfterSuccess
	if _, _, blocked := trafficInputs(step, finished, observed); !blocked {
		t.Fatal("readiness cannot prove success")
	}
}
