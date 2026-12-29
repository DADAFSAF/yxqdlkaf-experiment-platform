package persistence

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// A new incident may open on exactly the same operation before a worker
// has recorded the previous manual review's result.
func TestHTTPTaskCaseReviewIdentity(t *testing.T) {
	db := reviewRecoveryDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, err := db.ExecContext(ctx, q, args...); must(err) }
	store := Runs{DB: db}
	call := contract.ExecutionCall{RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "op", RequestID: "start", Action: contract.ActionStart, Deadline: time.Now().UTC().Add(15 * time.Second),
		Provider: contract.Ref{ID: "http-task", Version: "v1"}, Executor: contract.Ref{ID: "task-http", Version: "v1"}, BindingDigest: "binding"}
	must(store.RecordCall(ctx, call))
	must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "ok", ObservedAt: time.Now().UTC(), Delivery: contract.Dispatched, StartHandle: "op"}))
	exec("ALTER TABLE step_runs ADD COLUMN ordinal int")
	exec("UPDATE runs SET status='completed',finished_at=now(),slot_released_at=now()")
	observe := func(id string) ReviewRequest {
		t.Helper()
		call.RequestID, call.Action, call.Handle = id, contract.ActionInspect, "op"
		must(store.RecordCall(ctx, call))
		must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "seen", ObservedAt: time.Now().UTC(), Delivery: contract.Dispatched, Snapshot: &contract.OperationSnapshot{RemoteStatus: "running"}}))
		var seq int64
		must(db.QueryRowContext(ctx, "SELECT seq FROM run_events WHERE kind='execution_receipt_recorded' AND internal_request_id=$1", id).Scan(&seq))
		exec("INSERT INTO run_recovery_cases VALUES('run','op',NULL,$1,statement_timestamp())", id)
		return ReviewRequest{Operation: "op", Seq: seq}
	}
	first := observe("case-a")
	a, err := store.AcceptReview(ctx, "run", "a", first)
	must(err)
	if a.RecoveryID != "case-a" {
		t.Fatalf("missing original scope: %+v", a)
	}
	// Old records did not persist a case ID. Resolve them at the time of
	// the original key, not from the operation's currently open case.
	exec("UPDATE run_events SET payload=payload-'recovery_id' WHERE kind='review_accepted'")
	exec("UPDATE run_recovery_cases SET closed_at=statement_timestamp() WHERE recovery_id='case-a'")
	confirmed := a
	confirmed.State = "confirmed"
	if err := store.FinishReview(ctx, confirmed); !errors.Is(err, ErrReleaseUnconfirmed) {
		t.Fatalf("missing close event accepted: %v", err)
	}
	exec(`INSERT INTO run_events(run_id,seq,kind,payload) SELECT 'run',max(seq)+1,'task_recovery_closed','{"operation_id":"op","recovery_id":"case-a"}' FROM run_events`)
	second := observe("case-b")
	replay, err := (Runs{DB: db}).AcceptReview(ctx, "run", "a-replayed", first)
	must(err)
	if replay != a {
		t.Fatalf("old fact lost original binding: %+v", replay)
	}
	// A newer alias must never move a legacy acceptance to the next incident.
	const aliasScope = `UPDATE run_events SET payload=jsonb_set(payload,'{recovery_id}',to_jsonb($1::text))
	 WHERE kind='review_accepted' AND internal_request_id=(SELECT request_id FROM requests WHERE idem_key='a-replayed')`
	exec(aliasScope, "case-b")
	if got, err := store.Review(ctx, "run", a.ID); err == nil {
		t.Errorf("legacy incident reassigned through an alias: %+v", got)
	}
	exec(aliasScope, "case-a")
	b, err := store.AcceptReview(ctx, "run", "b", second)
	must(err)
	if b.ID == a.ID {
		t.Fatal("new incident silently reused pending review of closed incident")
	}
	if b.RecoveryID != "case-b" {
		t.Fatalf("new scope: %+v", b)
	}
	pending, err := (Runs{DB: db}).OutstandingReviews(ctx)
	must(err)
	if len(pending) != 2 {
		t.Fatalf("expected two independently bound reviews: %+v", pending)
	}
	for _, v := range pending {
		if (v.ID != a.ID || v.RecoveryID != "case-a") && (v.ID != b.ID || v.RecoveryID != "case-b") {
			t.Fatalf("scope changed on restart: %+v", v)
		}
	}
	control := contract.ControlCall{RunID: call.RunID, StepKey: call.StepKey, AttemptID: call.AttemptID, OperationID: call.OperationID, BindingDigest: call.BindingDigest, Provider: call.Provider, Executor: call.Executor, Binding: []byte(`{"handle_scope":"http-task"}`), Handle: "op", Action: contract.ActionInspect, RequestID: "manual", RecoveryID: "case-b", Deadline: time.Now().UTC().Add(2 * time.Second), CleanupDeadline: a.Deadline}
	if err := store.RecordCall(ctx, control.ExecutionCall()); !errors.Is(err, ErrReceiptConflict) {
		t.Fatalf("old budget authorized a new case: %v", err)
	}
	control.CleanupDeadline = b.Deadline
	must(store.RecordCall(ctx, control.ExecutionCall()))
	must(store.ValidateControlDispatch(ctx, control))
	// A second key cannot silently alter the budget between registration
	// and the dispatch check, even if the newest alias still looks valid.
	alias, err := store.AcceptReview(ctx, "run", "b-alias", second)
	must(err)
	if alias != b {
		t.Fatal("new key changed active review")
	}
	const changeBudget = `UPDATE run_events SET payload=jsonb_set(payload,'{deadline}',to_jsonb($1::timestamptz))
	 WHERE kind='review_accepted' AND internal_request_id=(SELECT request_id FROM requests WHERE idem_key='b')`
	exec(changeBudget, b.Deadline.Add(time.Minute))
	if err := store.ValidateControlDispatch(ctx, control); !errors.Is(err, ErrReceiptConflict) {
		t.Fatalf("conflicting budgets authorized dispatch: %v", err)
	}
	exec(changeBudget, b.Deadline)
	must(store.ValidateControlDispatch(ctx, control))
	exec(`UPDATE run_events SET payload=jsonb_set(payload,'{deadline}','"broken"') WHERE kind='review_accepted'
	 AND internal_request_id=(SELECT request_id FROM requests WHERE idem_key='b')`)
	if err := store.ValidateControlDispatch(ctx, control); !errors.Is(err, ErrReceiptConflict) {
		t.Errorf("malformed deadline should deny only this review: %v", err)
	}
	exec(changeBudget, b.Deadline)
	const changeState = `UPDATE run_events SET payload=jsonb_set(payload,'{state}',to_jsonb($1::text))
	 WHERE kind='review_accepted' AND internal_request_id=(SELECT request_id FROM requests WHERE idem_key='b')`
	exec(changeState, "already_closed")
	if err := store.ValidateControlDispatch(ctx, control); !errors.Is(err, ErrReceiptConflict) {
		t.Errorf("conflicting states authorized dispatch: %v", err)
	}
	exec(changeState, "pending")
	must(store.FinishReview(ctx, confirmed))
	must(store.FinishReview(ctx, confirmed))
	b.State = "confirmed"
	if err := store.FinishReview(ctx, b); !errors.Is(err, ErrReleaseUnconfirmed) {
		t.Fatalf("other closure released B: %v", err)
	}
	b.State, b.Gap = "needs_review", "original_release_unconfirmed"
	must(store.FinishReview(ctx, b))
	late, err := store.AcceptReview(ctx, "run", "b-after-finish", second)
	must(err)
	if late != b {
		t.Fatalf("late alias changed review outcome: %+v", late)
	}
	if got, err := store.Review(ctx, "run", b.ID); err != nil || got != b {
		t.Fatalf("failed to read completed review after redelivery: %+v %v", got, err)
	}
	if err := store.ValidateControlDispatch(ctx, control); !errors.Is(err, ErrReceiptConflict) {
		t.Fatalf("completed review still authorized dispatch: %v", err)
	}
	final, err := store.Review(ctx, "run", a.ID)
	must(err)
	if final != confirmed {
		t.Fatalf("old review changed: %+v", final)
	}
}

func TestTaskCaseExitThenRunning(t *testing.T) {
	db := reviewRecoveryDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store := Runs{DB: db}
	call := contract.ExecutionCall{RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "op", RequestID: "start", Action: contract.ActionStart, Deadline: time.Now().UTC().Add(10 * time.Second),
		Provider: contract.Ref{ID: "http-task", Version: "v1"}, Executor: contract.Ref{ID: "task-http", Version: "v1"}, BindingDigest: "binding"}
	must(store.RecordCall(ctx, call))
	must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "ok", ObservedAt: time.Now().UTC(), Delivery: contract.Dispatched, StartHandle: "op"}))
	_, err := db.ExecContext(ctx, `
 ALTER TABLE step_runs ADD COLUMN ordinal int DEFAULT 1;
 INSERT INTO plans VALUES('plan','{"steps":[{"target":{"authority":"test","resource_id":"one","revision":"1"}}]}');
 UPDATE runs SET status='completed',plan_id='plan',finished_at=now(),slot_released_at=now();
 INSERT INTO run_recovery_cases VALUES('run','op',NULL,'case',now());
 INSERT INTO run_events(run_id,step_key,attempt_id,seq,kind,payload)
 SELECT 'run','step','attempt',max(seq)+1,'task_recovery_opened',
 jsonb_build_object('run_id','run','operation_id','op','plan_id','plan','recovery_id','case','confirmed',false,
 'deadline',now()+interval '10 seconds','target',(SELECT snapshot#>'{steps,0,target}' FROM plans)) FROM run_events`)
	must(err)
	read := func() TaskCase {
		t.Helper()
		cases, err := (Runs{DB: db}).OpenTaskCases(ctx)
		must(err)
		if len(cases) != 1 {
			t.Fatalf("lost isolation: %+v", cases)
		}
		return cases[0]
	}
	initial := read()
	call.RecoveryID, call.Handle, call.Action, call.CleanupDeadline = initial.ID, "op", contract.ActionInspect, initial.Deadline
	call.Deadline = time.Now().UTC().Add(3 * time.Second)
	observe := func(id string, s contract.OperationSnapshot) {
		t.Helper()
		call.RequestID = id
		must(store.RecordCall(ctx, call))
		must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "result", ObservedAt: time.Now().UTC(), Delivery: contract.Dispatched, Snapshot: &s}))
	}
	observe("exit", contract.OperationSnapshot{RemoteStatus: "succeeded", Exited: true, CleanupPending: true})
	observe("late", contract.OperationSnapshot{RemoteStatus: "running"})
	if item := read(); !item.ExitObserved || item.Confirmed {
		t.Error("stale running response confirmed activity after exit")
	}
	stop := call
	stop.Action, stop.RequestID = contract.ActionStop, "stop"
	if err := store.RecordCall(ctx, stop); !errors.Is(err, ErrReceiptConflict) {
		t.Errorf("registered stop after exit: %v", err)
	}
	if read().StopRecorded {
		t.Error("restart now sees a spurious stop")
	}
	observe("released", contract.OperationSnapshot{RemoteStatus: "succeeded", Exited: true, Reclaimed: true})
	closed, err := store.TaskCaseClosed(ctx, ReviewResult{Run: "run", Operation: "op", RecoveryID: initial.ID})
	if err != nil || !closed {
		t.Fatalf("consistent exit and release failed: %v %v", closed, err)
	}
}
