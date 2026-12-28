package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestTrafficRecoveryClosesOnlyStepsWithConfirmedNonDelivery(t *testing.T) {
	for _, tc := range []struct {
		name    string
		attempt []contract.RecoveryAttempt
		closes  bool
	}{
		{name: "accepted", closes: true},
		{name: "conflicting intent without handle", attempt: []contract.RecoveryAttempt{{StepKey: "record", AttemptID: "attempt", IdentityConflict: true}}},
		{name: "intent only", attempt: []contract.RecoveryAttempt{{StepKey: "record", AttemptID: "attempt"}}, closes: true},
		{name: "confirmed non-delivery", attempt: []contract.RecoveryAttempt{{StepKey: "record", AttemptID: "attempt",
			StartRecorded: true, NotDispatched: true}}, closes: true},
		{name: "call recorded and delivery unresolved", attempt: []contract.RecoveryAttempt{{StepKey: "record", AttemptID: "attempt",
			StartRecorded: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := range tc.attempt {
				a := &tc.attempt[i]
				a.RunID, a.OperationType, a.BindingDigest = "run", "start", "frozen"
				a.Provider, a.Executor = recoveryTestBinding().ProviderImplementation, recoveryTestBinding().ExecutorImplementation
			}
			store := &trafficRecoveryFixture{}
			recovery := TrafficRecovery{Store: store, Plans: store}
			err := recovery.Sweep(t.Context(), []contract.RecoveryRun{{RunID: "run", PlanID: "plan",
				Status: "accepted", TerminalIncomplete: true, Attempts: tc.attempt}})
			if tc.closes {
				if err != nil || !store.finished || len(store.steps) != 1 || store.steps[0].FailureCode != "recovery_not_dispatched" {
					t.Fatalf("unexpected confirmed closure: %+v, %v", store, err)
				}
			} else if err == nil || store.finished || len(store.steps) != 0 {
				t.Fatalf("unconfirmed operation escaped isolation: %+v, %v", store, err)
			}
		})
	}
}

type trafficRecoveryFixture struct {
	steps    []persistence.TrafficCompletion
	finished bool
}

func (f *trafficRecoveryFixture) Find(context.Context, string) (planner.Snapshot, error) {
	return planner.Snapshot{Execution: planner.Execution{Steps: []planner.ExecutionStep{
		{ID: "record", Binding: recoveryTestBinding(), Capability: contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}, AdapterContract: contract.Ref{ID: capability.HTTPRecordAdapter, Version: "v1"}},
	}}}, nil
}

func (f *trafficRecoveryFixture) UnfinishedTrafficSteps(context.Context, string) (map[string]bool, error) {
	return map[string]bool{"record": true}, nil
}

func (f *trafficRecoveryFixture) CompleteTrafficStep(_ context.Context, result persistence.TrafficCompletion) error {
	f.steps = append(f.steps, result)
	return nil
}

func (f *trafficRecoveryFixture) CompleteTrafficRun(context.Context, string, bool, time.Time) error {
	f.finished = true
	return nil
}

func TestRecoveryRequiresNativeRelease(t *testing.T) {
	attempt := contract.RecoveryAttempt{OperationType: "start", Provider: recoveryTestBinding().ProviderImplementation, BindingDigest: "frozen", RunID: "run", StepKey: "record", AttemptID: "attempt", OperationID: "operation",
		Handle: "native", StartRecorded: true, Reclaimed: true, Executor: contract.Ref{ID: capability.NativeExecutor, Version: "v1"}}
	pending := []contract.RecoveryRun{{RunID: "run", PlanID: "plan", Status: "running", TerminalIncomplete: true, Attempts: []contract.RecoveryAttempt{attempt}}}
	store := &trafficRecoveryFixture{}
	recovery := TrafficRecovery{Store: store, Plans: store}
	checkBlocked := func() {
		t.Helper()
		if err := recovery.Sweep(t.Context(), pending); err == nil || store.finished || len(store.steps) != 0 {
			t.Fatalf("unconfirmed release: %v %+v", err, store)
		}
	}
	checkBlocked()
	calls := 0
	recovery.ReleaseOriginal = func(ref contract.RecoveryAttempt) error {
		if ref.RunID != "run" || ref.AttemptID != "attempt" || ref.OperationID != "operation" || ref.Handle != "native" {
			t.Fatal(ref)
		}
		calls++
		if calls == 1 {
			return errors.New("cgroup still populated")
		}
		return nil
	}
	checkBlocked()
	if err := recovery.Sweep(t.Context(), pending); err != nil || !store.finished || calls != 2 || len(store.steps) != 1 || store.steps[0].FailureCode != "recovery_result_unconfirmed" {
		t.Fatalf("release retry: %v %+v", err, store)
	}
}

func recoveryTestBinding() planner.ExecutionBinding {
	return planner.ExecutionBinding{ContractDigest: "frozen", ProviderImplementation: contract.Ref{ID: "tool", Version: "v1"}, ExecutorImplementation: contract.Ref{ID: capability.NativeExecutor, Version: "v1"}}
}
