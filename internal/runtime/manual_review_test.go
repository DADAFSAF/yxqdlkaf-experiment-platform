package runtime

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type taskReviewFixture struct {
	ReviewStore
	trafficRecoveryFixture
	recoveryQueryRouter
	attempt contract.RecoveryAttempt
	wait    bool
	reviews []persistence.ReviewResult
}

func (f *taskReviewFixture) RecoverySnapshot(context.Context) ([]contract.RecoveryRun, error) {
	return []contract.RecoveryRun{{
		RunID: "run", PlanID: "plan", Status: "needs_review", TerminalIncomplete: true,
		Attempts: []contract.RecoveryAttempt{f.attempt},
	}}, nil
}

func (f *taskReviewFixture) Find(context.Context, string) (planner.Snapshot, error) {
	a := f.attempt
	return planner.Snapshot{Execution: planner.Execution{Steps: []planner.ExecutionStep{{
		ID: a.StepKey, Capability: capability.HTTPTaskRef, AdapterContract: a.Provider,
		Binding: planner.ExecutionBinding{ContractDigest: a.BindingDigest, ProviderImplementation: a.Provider, ExecutorImplementation: a.Executor},
	}}}}, nil
}

func (f *taskReviewFixture) Control(ctx context.Context, c contract.ControlCall) (contract.ControlReceipt, error) {
	if !f.wait {
		return f.recoveryQueryRouter.Control(ctx, c)
	}
	f.calls = append(f.calls, c)
	<-ctx.Done()
	return contract.ControlReceipt{Delivery: contract.DispatchUnknown, ObservedAt: time.Now()}, ctx.Err()
}

func (f *taskReviewFixture) FinishReview(ctx context.Context, result persistence.ReviewResult) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.reviews = append(f.reviews, result)
	return nil
}

func TestHTTPTaskManualReviewDeadline(t *testing.T) {
	for _, tc := range []struct {
		name, gap string
		reads     int
	}{
		{"running", "original_receipt_incomplete", 1},
		{"expired at restart", "review_deadline_elapsed", 0},
		{"expired during query", "review_deadline_elapsed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &taskReviewFixture{wait: tc.name == "expired during query"}
				f.attempt = contract.RecoveryAttempt{
					RunID: "run", StepKey: "record", OperationType: "start", AttemptID: "attempt", OperationID: "op",
					Provider:      contract.Ref{ID: capability.HTTPTaskAdapter, Version: "v1"},
					Executor:      contract.Ref{ID: capability.HTTPTaskExecutor, Version: "v1"},
					BindingDigest: "frozen", StartRecorded: true, StopRecorded: true, StopAccepted: true, Handle: "op",
				}
				ledger := new(testExecutionLedger)
				worker := &ReviewWorker{Store: f, Recovery: TrafficRecovery{
					Plans: f, Store: f, Dispatch: RecordedDispatch{Router: f, Ledger: ledger},
				}}
				rt := TrafficRuntime{Parent: t.Context(), Gate: &AdmissionGate{}}
				slot := &RunSlot{runID: "run"}
				rt.Gate.slot.Store(slot)
				v := persistence.ReviewResult{Run: "run", Operation: "op", ID: "review", Deadline: time.Now()}
				if tc.reads > 0 {
					v.Deadline = v.Deadline.Add(time.Second)
				}
				if err := rt.reviewOne(worker, v); err != nil {
					t.Fatal(err)
				}
				if len(f.calls) != tc.reads || ledger.receipts != tc.reads || rt.Gate.slot.Load() != slot || f.finished || len(f.steps) != 0 {
					t.Fatalf("unexpected reads or release: %+v", f.calls)
				}
				for _, c := range f.calls {
					if c.Action != contract.ActionInspect || c.Handle != "op" || !c.Deadline.Equal(v.Deadline) {
						t.Fatalf("escaped original review: %+v", c)
					}
				}
				v.State, v.Gap = "needs_review", tc.gap
				if len(f.reviews) != 1 || f.reviews[0] != v {
					t.Fatalf("got %+v, want %+v", f.reviews, v)
				}
			})
		})
	}
}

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
