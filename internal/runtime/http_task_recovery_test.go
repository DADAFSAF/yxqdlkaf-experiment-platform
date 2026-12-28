package runtime

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestTaskWaitAtRecovery(t *testing.T) {
	deadline := time.Unix(1000, 0)
	early, late := deadline.Add(-time.Second), deadline.Add(time.Second)
	earlier := early.Add(-time.Second)
	for _, tc := range []struct {
		name            string
		cancel, release *time.Time
		previous, want  string
	}{
		{"before-cutoff", nil, &early, "", ""},
		{"at-cutoff", nil, &deadline, "", "task_wait_timeout"},
		{"cancel-before-cutoff", &early, &late, "", "run_cancelled"},
		{"cancel-after-cutoff", &late, nil, "", "task_wait_timeout"},
		{"sibling-cancelled", &early, &earlier, "", ""},
		{"prior-decision", &early, &late, "dependency_lost", "dependency_lost"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := contract.RecoveryAttempt{Deadline: deadline, StopRequestedAt: tc.cancel, ReleaseObservedAt: tc.release, WaitFailure: tc.previous}
			if got, until := taskWaitAtRecovery(a, late); got != tc.want || !until.IsZero() {
				t.Fatalf("decision=%q deadline=%v want %q and no further wait", got, until, tc.want)
			}
		})
	}
	if got, until := taskWaitAtRecovery(contract.RecoveryAttempt{Deadline: deadline}, early); got != "" || !until.Equal(deadline) {
		t.Fatalf("original clock changed: decision=%q deadline=%v", got, until)
	}
}

type recoveryQueryRouter struct {
	ExecutionRouter
	calls []contract.ControlCall
}

func (r *recoveryQueryRouter) Control(_ context.Context, c contract.ControlCall) (contract.ControlReceipt, error) {
	r.calls = append(r.calls, c)
	return contract.ControlReceipt{Delivery: contract.Dispatched, ObservedAt: time.Now(), Snapshot: &contract.OperationSnapshot{RemoteStatus: "running"}}, nil
}

func TestHTTPTaskContradictoryRecovery(t *testing.T) {
	for _, op := range []string{"op", ""} {
		a := contract.RecoveryAttempt{OperationID: op, Handle: "op", StartRecorded: true, NotDispatched: op != "",
			Executor: contract.Ref{ID: "task-http", Version: "v1"}, Binding: []byte(`{"handle_scope":"http-task"}`)}
		if reviewableAttempt(a, op) {
			t.Errorf("accepted review for disputed operation %q", op)
		}
		for _, manual := range []bool{false, true} {
			router := new(recoveryQueryRouter)
			r := TrafficRecovery{Dispatch: RecordedDispatch{Router: router, Ledger: new(testExecutionLedger)}}
			err := recoverHTTPTask(r, t.Context(), a, planner.ExecutionStep{}, &persistence.TrafficCompletion{}, manual)
			if !errors.Is(err, errOriginalNeedsReview) || len(router.calls) != 0 {
				t.Errorf("op=%q manual=%v err=%v calls=%d", op, manual, err, len(router.calls))
			}
		}
	}
}

func TestAcceptedStopReadBudget(t *testing.T) {
	for _, tc := range []struct {
		name             string
		review, accepted bool
		reads            int
	}{
		{"accepted", false, true, 3},
		{"uncertain", false, false, 1},
		{"review", true, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				deadline := time.Now().Add(600 * time.Millisecond)
				a := contract.RecoveryAttempt{OperationID: "op", Handle: "op", StartRecorded: true, StopRecorded: true, StopAccepted: tc.accepted, CleanupDeadline: &deadline, Binding: []byte(`{"handle_scope":"http-task"}`)}
				router := new(recoveryQueryRouter)
				ledger := new(testExecutionLedger)
				r := TrafficRecovery{Dispatch: RecordedDispatch{Router: router, Ledger: ledger}}
				var result persistence.TrafficCompletion
				err := recoverHTTPTask(r, t.Context(), a, planner.ExecutionStep{}, &result, tc.review)
				if !errors.Is(err, errOriginalNeedsReview) || result.Remote != nil || len(router.calls) != tc.reads || ledger.receipts != tc.reads || time.Now().After(deadline) {
					t.Fatalf("unconfirmed stop err=%v calls=%d receipts=%d", err, len(router.calls), ledger.receipts)
				}
				ids := map[string]bool{}
				for _, call := range router.calls {
					if call.Action != contract.ActionInspect || call.Handle != "op" || call.RequestID == "" || ids[call.RequestID] {
						t.Fatal("duplicate request or mutation")
					}
					ids[call.RequestID] = true
					if tc.review {
						if !call.CleanupDeadline.IsZero() {
							t.Fatal("manual review borrowed cleanup capacity")
						}
					} else if !call.CleanupDeadline.Equal(deadline) || call.Deadline.After(deadline) {
						t.Fatal("extended original deadline")
					}
				}
			})
		})
	}
}

type modelRecoveryRouter struct {
	countingRouter
	reads []contract.ControlCall
}

func (r *modelRecoveryRouter) Control(_ context.Context, c contract.ControlCall) (contract.ControlReceipt, error) {
	r.reads = append(r.reads, c)
	calls := int64(1)
	return contract.ControlReceipt{Delivery: contract.Dispatched, ObservedAt: time.Now(), Snapshot: &contract.OperationSnapshot{
		Exited: true, Reclaimed: true, RemoteStatus: "succeeded",
		RemoteFacts: &contract.RemoteFacts{TraceID: "1234567890abcdef1234567890abcdef", ModelCalls: &calls, Records: &contract.RecordEvidence{Status: "available", Digest: "digest"}},
	}}, nil
}

func TestModelRecoveryKeepsOriginalObservation(t *testing.T) {
	now := time.Now()
	cutoff := now.Add(-time.Minute)
	for _, tc := range []struct {
		name   string
		stop   *time.Time
		want   string
		manual bool
	}{
		{"timeout", nil, "task_wait_timeout", false},
		{"cancel_before_timeout", &cutoff, "run_cancelled", false},
		{"manual_timeout", nil, "task_wait_timeout", true},
		{"scoring_timeout", nil, "task_wait_timeout", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			until := time.Now().Add(3 * time.Second)
			a := contract.RecoveryAttempt{RunID: "r", StepKey: "a", AttemptID: "attempt-a", OperationID: "op", Handle: "job", StartRecorded: true, StopRequestedAt: tc.stop, Deadline: now.Add(-time.Second), CleanupDeadline: &until, Binding: []byte(`{"handle_scope":"http-task-lookup"}`)}
			if tc.name == "scoring_timeout" {
				a.StepKey, a.AttemptID, a.Handle = "sa", "attempt-sa", "grading-job"
				a.Binding = []byte(`{"handle_scope":"http-task-lookup","score_from":{"step":"a","output":"records"}}`)
			}
			router, ledger := new(modelRecoveryRouter), new(testExecutionLedger)
			recovery := TrafficRecovery{Dispatch: RecordedDispatch{Router: router, Ledger: ledger}}
			done := persistence.TrafficCompletion{RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID}
			if err := recoverHTTPTask(recovery, t.Context(), a, planner.ExecutionStep{}, &done, tc.manual); err != nil {
				t.Fatal(err)
			}
			if router.starts != 0 || len(router.reads) != 1 || ledger.receipts != 1 {
				t.Fatalf("unexpected calls: %+v", router)
			}
			call := router.reads[0]
			if call.Action != contract.ActionInspect || call.AttemptID != a.AttemptID || call.Handle != a.Handle || call.OperationID != a.OperationID || call.WaitFailure != tc.want {
				t.Fatalf("wrong recovery lookup: %+v", call)
			}
			if done.FailureCode != tc.want || done.Remote == nil || done.Remote.OperationID != a.Handle || done.Remote.Facts == nil {
				t.Fatalf("local wait or task lost: %+v", done)
			}
			facts := done.Remote.Facts
			if facts.ModelCalls == nil || *facts.ModelCalls != 1 || facts.Records == nil || facts.Records.Digest != "digest" || facts.TraceID != "1234567890abcdef1234567890abcdef" {
				t.Fatalf("lost original facts: %+v", facts)
			}
		})
	}
}
