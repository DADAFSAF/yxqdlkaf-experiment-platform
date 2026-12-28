package runtime

import (
	"context"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestManualReviewScope(t *testing.T) {
	original := contract.RecoveryAttempt{
		OperationID: "op", Handle: "task", StartRecorded: true,
		Executor: contract.Ref{ID: capability.HarnessExecutor, Version: "v1"},
	}
	if reviewableAttempt(original, "op") {
		t.Fatal("retired executor is read-only")
	}
	original.Executor.ID = capability.NativeExecutor
	original.Reclaimed = true
	if !reviewableAttempt(original, "op") || reviewableAttempt(original, "other") {
		t.Fatal("review must inspect only the referenced operation")
	}
	for _, tc := range []struct {
		name   string
		change func(*contract.RecoveryAttempt)
	}{
		{"no handle", func(a *contract.RecoveryAttempt) { a.Handle = "" }},
		{"no recorded start", func(a *contract.RecoveryAttempt) { a.StartRecorded = false }},
		{"inconsistent delivery", func(a *contract.RecoveryAttempt) { a.NotDispatched = true }},
		{"unsupported version", func(a *contract.RecoveryAttempt) { a.Executor.Version = "v2" }},
		{"live native process", func(a *contract.RecoveryAttempt) { a.Reclaimed = false }},
	} {
		a := original
		tc.change(&a)
		if reviewableAttempt(a, "op") {
			t.Errorf("%s should stay isolated", tc.name)
		}
	}
}

type pairedReviewFixture struct {
	trafficRecoveryFixture
}

func (f *pairedReviewFixture) Find(context.Context, string) (planner.Snapshot, error) {
	return planner.Snapshot{Execution: planner.Execution{Steps: []planner.ExecutionStep{
		{ID: "record", Binding: recoveryTestBinding(), Capability: contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}, AdapterContract: contract.Ref{ID: capability.HTTPRecordAdapter, Version: "v1"}},
		{ID: "play", Binding: recoveryTestBinding(), Capability: contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}, AdapterContract: contract.Ref{ID: capability.HTTPReplayAdapter, Version: "v1"}},
	}}}, nil
}

func (f *pairedReviewFixture) UnfinishedTrafficSteps(context.Context, string) (map[string]bool, error) {
	pending := map[string]bool{"record": true, "play": true}
	for _, step := range f.steps {
		delete(pending, step.StepKey)
	}
	return pending, nil
}

func TestManualReviewReleasesOnlySelectedOperation(t *testing.T) {
	store := &pairedReviewFixture{}
	var released []string
	recovery := TrafficRecovery{Plans: store, Store: store, ReleaseOriginal: func(ref contract.RecoveryAttempt) error {
		released = append(released, ref.OperationID)
		return nil
	}}
	run := contract.RecoveryRun{RunID: "run", PlanID: "plan", Status: "needs_review", TerminalIncomplete: true}
	for _, key := range []string{"record", "play"} {
		run.Attempts = append(run.Attempts, contract.RecoveryAttempt{
			OperationType: "start", Provider: recoveryTestBinding().ProviderImplementation, BindingDigest: "frozen", RunID: "run", StepKey: key, AttemptID: "attempt-" + key, OperationID: "op-" + key,
			Handle: "handle-" + key, StartRecorded: true, Reclaimed: true,
			Executor: contract.Ref{ID: capability.NativeExecutor, Version: "v1"},
		})
	}
	check := func(op string, n int, finished bool) {
		t.Helper()
		if err := recovery.recoverIsolated(t.Context(), run, op); err != nil {
			t.Fatal(err)
		}
		if len(released) != n || len(store.steps) != n || store.finished != finished {
			t.Fatalf("review %s released %v, steps=%d finished=%v", op, released, len(store.steps), store.finished)
		}
	}
	check("op-play", 1, false)
	if released[0] != "op-play" || store.steps[0].StepKey != "play" {
		t.Fatal(released, store.steps)
	}
	check("op-play", 1, false)
	check("op-record", 2, true)
	if released[1] != "op-record" {
		t.Fatal(released)
	}
}

func TestRecoveryRejectsContradictoryHandles(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*contract.RecoveryAttempt)
	}{
		{"conflicting events", func(a *contract.RecoveryAttempt) { a.IdentityConflict = true }},
		{"missing start", func(a *contract.RecoveryAttempt) { a.StartRecorded = false }},
		{"non-delivery with handle", func(a *contract.RecoveryAttempt) { a.NotDispatched = true }},
		{"missing operation", func(a *contract.RecoveryAttempt) { a.OperationID = "" }},
		{"missing handle", func(a *contract.RecoveryAttempt) { a.Handle = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := contract.RecoveryAttempt{OperationType: "start", Provider: recoveryTestBinding().ProviderImplementation, BindingDigest: "frozen", RunID: "run", StepKey: "record", AttemptID: "attempt", OperationID: "op",
				Handle: "handle", StartRecorded: true, Reclaimed: true, Executor: contract.Ref{ID: capability.NativeExecutor, Version: "v1"}}
			tc.change(&a)
			store := &trafficRecoveryFixture{}
			recovery := TrafficRecovery{Store: store, Plans: store, ReleaseOriginal: func(contract.RecoveryAttempt) error {
				t.Fatal("released an unverified handle")
				return nil
			}}
			run := contract.RecoveryRun{RunID: "run", PlanID: "plan", Status: "running", TerminalIncomplete: true, Attempts: []contract.RecoveryAttempt{a}}
			if err := recovery.Sweep(t.Context(), []contract.RecoveryRun{run}); err == nil || len(store.steps) != 0 || store.finished || reviewableAttempt(a, "op") {
				t.Fatalf("unverified operation escaped isolation: %v %+v", err, store)
			}
			run.Attempts[0].Executor.ID = capability.HarnessExecutor
			if reviewableAttempt(run.Attempts[0], "op") {
				t.Fatal("unverified remote task eligible for inspection")
			}
		})
	}
}
