package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type caseReviewFixture struct {
	ReviewStore
	open      []persistence.TaskCase
	closed    bool
	verifyErr error
	finished  []persistence.ReviewResult
	attempt   contract.RecoveryAttempt
}

func (f *caseReviewFixture) RecoverySnapshot(context.Context) ([]contract.RecoveryRun, error) {
	return []contract.RecoveryRun{{RunID: "run", Status: "completed", OpenRecoveryCase: true}}, nil
}
func (f *caseReviewFixture) OpenTaskCases(context.Context) ([]persistence.TaskCase, error) {
	return f.open, nil
}
func (f *caseReviewFixture) RecoveryAttempts(context.Context, string) ([]contract.RecoveryAttempt, error) {
	return []contract.RecoveryAttempt{f.attempt}, nil
}
func (f *caseReviewFixture) Find(context.Context, string) (planner.Snapshot, error) {
	a := f.attempt
	return planner.Snapshot{Execution: planner.Execution{Steps: []planner.ExecutionStep{{ID: a.StepKey, Target: f.open[0].Target, Binding: planner.ExecutionBinding{ContractDigest: a.BindingDigest, ProviderImplementation: a.Provider, ExecutorImplementation: a.Executor}}}}}, nil
}
func (f *caseReviewFixture) TaskCaseClosed(ctx context.Context, v persistence.ReviewResult) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return f.closed && v.Run == "run" && v.Operation == "op" && v.RecoveryID == "A", f.verifyErr
}
func (f *caseReviewFixture) FinishReview(_ context.Context, v persistence.ReviewResult) error {
	f.finished = append(f.finished, v)
	return nil
}

func TestManualTaskCaseScope(t *testing.T) {
	for _, tc := range []struct {
		name                                   string
		sameOpen, closed, expired, interrupted bool
		wantCalls                              int
		wantState                              string
	}{
		{"restart-after-close", false, true, false, false, 0, "confirmed"},
		{"expired-closed", false, true, true, false, 0, "confirmed"},
		{"missing-close", false, false, false, false, 0, "needs_review"},
		{"running-inspect-only", true, false, false, false, 1, "needs_review"},
		{"expired-still-open", true, false, true, false, 0, "needs_review"},
		{"interrupted-verify", false, false, false, true, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := contract.RecoveryAttempt{RunID: "run", StepKey: "step", AttemptID: "attempt", OperationType: "start", OperationID: "op", Handle: "op", StartRecorded: true, Reclaimed: true,
				Provider: contract.Ref{ID: "http-task", Version: "v1"}, Executor: contract.Ref{ID: "task-http", Version: "v1"}, BindingDigest: "binding", Binding: []byte(`{"handle_scope":"http-task"}`)}
			item := persistence.TaskCase{Run: "run", Operation: "op", ID: "B", Plan: "plan", Target: planner.TargetIdentity{Authority: "test", ResourceID: "one", Revision: "1"}}
			if tc.sameOpen {
				item.ID = "A"
			}
			fixture := &caseReviewFixture{open: []persistence.TaskCase{item}, attempt: a, closed: tc.closed}
			if tc.interrupted {
				fixture.verifyErr = context.Canceled
			}
			gate := &AdmissionGate{recovered: true}
			other := &RunSlot{runID: "other"}
			gate.slot.Store(other)
			router := new(recoveryQueryRouter)
			worker := &ReviewWorker{Store: fixture, Recovery: TrafficRecovery{Plans: fixture, Dispatch: RecordedDispatch{Router: router, Ledger: new(testExecutionLedger)}}}
			rt := TrafficRuntime{Parent: t.Context(), Gate: gate}
			v := persistence.ReviewResult{Run: "run", ID: "review", Operation: "op", RecoveryID: "A", Deadline: time.Now().Add(time.Second)}
			if tc.expired {
				v.Deadline = time.Now().Add(-time.Second)
			}
			err := rt.reviewOne(worker, v)
			if len(router.calls) != tc.wantCalls || gate.slot.Load() != other {
				t.Fatalf("unexpected dispatch count %d or other owner's slot changed", len(router.calls))
			}
			for _, c := range router.calls {
				if c.RecoveryID != "A" || c.Action != contract.ActionInspect || !c.CleanupDeadline.Equal(v.Deadline) {
					t.Fatalf("control escaped original scope: %+v", c)
				}
			}
			if tc.interrupted {
				if !errors.Is(err, context.Canceled) || len(fixture.finished) != 0 {
					t.Fatalf("uncertain closure finalized: %v %+v", err, fixture.finished)
				}
				return
			}
			if err != nil || len(fixture.finished) != 1 || fixture.finished[0].State != tc.wantState {
				t.Fatalf("result %v %+v", err, fixture.finished)
			}
		})
	}
}

func TestTaskCaseRestartStopGuard(t *testing.T) {
	for _, tc := range []struct {
		name            string
		stopped, exited bool
		want            int
	}{
		{"fresh-running", false, false, 3},
		{"previous-stop", true, false, 1},
		{"exit-without-release", false, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := persistence.TaskCase{ID: "A", Run: "run", Plan: "plan", Operation: "op", Deadline: time.Now().UTC().Add(5 * time.Second), StopRecorded: tc.stopped, ExitObserved: tc.exited, Target: planner.TargetIdentity{Authority: "test", ResourceID: "one", Revision: "1"}}
			fixture := &caseReviewFixture{open: []persistence.TaskCase{item}, attempt: contract.RecoveryAttempt{
				RunID: "run", StepKey: "step", AttemptID: "attempt", OperationType: "start", OperationID: "op", Handle: "op", StartRecorded: true, Reclaimed: true, ExitObserved: true,
				Provider: contract.Ref{ID: "http-task", Version: "v1"}, Executor: contract.Ref{ID: "task-http", Version: "v1"}, BindingDigest: "binding", Binding: []byte(`{"handle_scope":"http-task"}`)}}
			router := new(recoveryQueryRouter)
			recovery := TrafficRecovery{Plans: fixture, Dispatch: RecordedDispatch{Router: router, Ledger: new(testExecutionLedger)}}
			ctx, cancel := context.WithDeadline(t.Context(), item.Deadline)
			defer cancel()
			err := recovery.checkTaskCase(ctx, fixture, item, item.Deadline, false)
			if !errors.Is(err, errOriginalNeedsReview) || len(router.calls) != tc.want {
				t.Fatalf("err=%v calls=%d want=%d", err, len(router.calls), tc.want)
			}
			for i, c := range router.calls {
				want := contract.ActionInspect
				if i == 1 {
					want = contract.ActionStop
				}
				if c.Action != want || c.RecoveryID != item.ID || c.Deadline.After(item.Deadline) {
					t.Fatalf("unexpected control: %+v", c)
				}
			}
		})
	}
}

func TestOrdinaryReviewCannotAdoptNewIncident(t *testing.T) {
	fixture := &caseReviewFixture{open: []persistence.TaskCase{{ID: "new", Run: "run", Operation: "op", Target: planner.TargetIdentity{Authority: "test", ResourceID: "old", Revision: "1"}}}}
	gate := &AdmissionGate{}
	gate.slot.Store(&RunSlot{runID: "run"})
	gate.HoldTarget(fixture.open[0])()
	worker := &ReviewWorker{Store: fixture}
	rt := TrafficRuntime{Parent: t.Context(), Gate: gate}
	v := persistence.ReviewResult{Run: "run", ID: "review", Operation: "op", Deadline: time.Now().Add(time.Second)}
	if err := rt.reviewOne(worker, v); err != nil || len(fixture.finished) != 1 || fixture.finished[0].State != "confirmed" || len(gate.cases) != 1 || gate.cases[0].ID != "new" || gate.slot.Load() != nil || !gate.recovered {
		t.Fatalf("ordinary review crossed into later incident: %v %+v", err, fixture.finished)
	}
	target := fixture.open[0].Target
	if _, err := gate.acquire("blocked", "", []planner.ExecutionStep{{Target: target}}); !errors.Is(err, ErrRecoveryPending) {
		t.Fatalf("original target allowed: %v", err)
	}
	target.ResourceID = "unrelated"
	if _, err := gate.acquire("next", "", []planner.ExecutionStep{{Target: target}}); err != nil {
		t.Fatalf("unrelated target still blocked: %v", err)
	}
}
