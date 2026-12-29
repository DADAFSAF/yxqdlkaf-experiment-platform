package persistence

import (
	"encoding/json"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestScoreReceiptMatchesOriginal(t *testing.T) {
	r := contract.RecordEvidence{Status: "available", Digest: "d", Fingerprints: []string{"f"}}
	src := contract.ScoreEvidence{Run: "r", Step: "a", Attempt: "try", Task: "job", Records: r}
	raw, _ := json.Marshal(src)
	previous := []evaluation.RemoteObservation{{Step: "a", AttemptID: "try", OperationID: "job", Status: "succeeded", Facts: &contract.RemoteFacts{Records: &r}}}
	check := evaluation.RecordCheck{ScoreFor: "a"}
	if !bindScoreReceipt(&check, "r", raw, previous) || check.SourceAttempt != "try" || check.SourceDigest != "d" {
		t.Fatal("lost score origin")
	}
	if bindScoreReceipt(&check, "r", raw, nil) || bindScoreReceipt(&check, "other", raw, previous) {
		t.Fatal("uncommitted or foreign evidence")
	}
	for _, change := range []func(*contract.ScoreEvidence){
		func(e *contract.ScoreEvidence) { e.Step = "b" }, func(e *contract.ScoreEvidence) { e.Attempt = "other" }, func(e *contract.ScoreEvidence) { e.Task = "other" }, func(e *contract.ScoreEvidence) { e.Records.Fingerprints = []string{"other"} },
	} {
		changed := src
		change(&changed)
		bad, _ := json.Marshal(changed)
		if bindScoreReceipt(&check, "r", bad, previous) {
			t.Fatal("mismatched score accepted")
		}
	}
}

func TestScoreReceiptRequiresUniqueSource(t *testing.T) {
	records := contract.RecordEvidence{Status: "available", Digest: "digest"}
	raw, err := json.Marshal(contract.ScoreEvidence{Run: "run", Step: "a", Attempt: "try", Task: "job", Records: records})
	if err != nil {
		t.Fatal(err)
	}
	original := evaluation.RemoteObservation{Step: "a", AttemptID: "try", OperationID: "job", Status: "succeeded", Facts: &contract.RemoteFacts{Records: &records}}
	other := original
	other.OperationID = "other-job"
	for _, observations := range [][]evaluation.RemoteObservation{{original, other}, {other, original}} {
		check := evaluation.RecordCheck{ScoreFor: "a"}
		if bindScoreReceipt(&check, "run", raw, observations) || check.SourceAttempt != "" || check.SourceDigest != "" {
			t.Error("ambiguous scoring input was bound")
		}
	}
	other.AttemptID = "previous"
	if !bindScoreReceipt(&evaluation.RecordCheck{ScoreFor: "a"}, "run", raw, []evaluation.RemoteObservation{other, original}) {
		t.Fatal("stale observation hid the original")
	}
}

func TestModelUsageSeparatesTaskRoles(t *testing.T) {
	total := &evaluation.ModelUsage{}
	tested, scored := &evaluation.ModelCallUsage{}, &evaluation.ModelCallUsage{}
	zero := int64(0)
	recordModelUsage(total, tested, &contract.RemoteFacts{ModelCalls: &zero}, 2)
	recordModelUsage(total, scored, nil, 3)
	if tested.Measured != 1 || tested.Confirmed != 0 || tested.Held != 0 || scored.Unmeasured != 1 || scored.Held != 3 || total.MeasuredTasks != 1 || total.Held != 3 {
		t.Fatalf("unexpected totals: %+v tested=%+v scored=%+v", total, tested, scored)
	}
}

func TestDataReportsUseFrozenAdapter(t *testing.T) {
	for _, adapter := range []string{capability.GeneratorImplementation, capability.ComparisonAdapter} {
		step := planner.ExecutionStep{Capability: contract.Ref{ID: "data.custom", Version: "v1"}, AdapterContract: contract.Ref{ID: adapter, Version: "v1"}}
		if !matchesReportAdapter(step, adapter, contract.Ref{}) || matchesReportAdapter(step, capability.HTTPTaskAdapter, step.Capability) {
			t.Fatalf("incorrect report routing: %+v", step)
		}
	}
}

func TestScoringCompletionDistinguishesNonDelivery(t *testing.T) {
	for _, tc := range []struct {
		name, attempt, status, reason, want string
		skipped                             bool
	}{
		{"crash_before_intent", "", "", "recovery_not_dispatched", "scoring_not_dispatched", false},
		{"confirmed_refusal", "a", "not_dispatched", "step_not_dispatched", "scoring_not_dispatched", false},
		{"cancelled_before_launch", "a", "not_dispatched", "run_cancelled", "scoring_not_dispatched", false},
		{"dependency_skipped", "", "", "prerequisite_unavailable", "prerequisite_unavailable", true},
		{"budget_skipped", "", "", "model_budget_exhausted", "model_budget_exhausted", true},
		{"called_but_failed", "a", "reclaimed", "remote_failed", "scoring_call_failed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := scoringUnavailable(trafficStepFact{Skipped: tc.skipped, FailureCode: tc.reason}, tc.attempt, tc.status); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}
