package persistence

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// The reviewers use separate connections to the same private schema.
func reviewRecoveryDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("PG_V3_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL test database")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test database configuration")
	}
	schema := "review_" + newRecordID()
	cfg.RuntimeParams["search_path"] = schema
	cfg.RuntimeParams["application_name"] = schema
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(3)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err = db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.ExecContext(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("remove %s: %v", schema, err)
		}
	})
	_, err = db.ExecContext(ctx, `
 CREATE TABLE runs(run_id text PRIMARY KEY, status text, finished_at timestamptz, stop_requested boolean, started_at timestamptz, outcome_reason text,
 accepted_at timestamptz, slot_released_at timestamptz, cleanup jsonb, outcome_event_seq bigint, plan_id text);
 CREATE TABLE step_runs(run_id text,step_key text,status text,ended_at timestamptz,effective_at timestamptz,ready_at timestamptz,error_code text);
 CREATE TABLE attempts(run_id text, step_key text, attempt_id text, operation_id text, binding_digest text, binding jsonb, external_handle jsonb, operation_type text,provider_ref jsonb, executor_ref jsonb,external_idem_key text,deadline_at timestamptz,attempt_no int,status text,intent jsonb,intent_digest text);
 CREATE TABLE run_events(run_id text, seq bigint, step_key text, attempt_id text, kind text, occurred_at timestamptz, observed_at timestamptz, payload jsonb, internal_request_id text, result_id text, PRIMARY KEY(run_id,seq));
 CREATE TABLE requests(request_id text PRIMARY KEY,source text,operation text,idem_key text,request_digest text,run_id text,operation_id text,reconcile_id text,accepted_at timestamptz, UNIQUE(operation, run_id, operation_id, idem_key));
 CREATE TABLE plans(plan_id text,snapshot jsonb);
 CREATE TABLE evaluations(run_id text,initial boolean,evaluation_id text);
 CREATE TABLE resource_leases(owner_run text,released_at timestamptz,release_state text);
 CREATE TABLE artifact_uses(run_id text,released_at timestamptz,step_key text,attempt_id text,input_slot text,release_reason jsonb);
 CREATE TABLE run_recovery_cases(run_id text,operation_id text,closed_at timestamptz,recovery_id text PRIMARY KEY,opened_at timestamptz);
 INSERT INTO runs(run_id,status,stop_requested,accepted_at) VALUES('run','needs_review',false,now()-interval '1 minute');
 INSERT INTO step_runs(run_id,step_key,status) VALUES('run','step','pending');
 INSERT INTO attempts VALUES('run','step','attempt','op','binding','{"handle_scope":"http-task"}',null,'start',
 '{"id":"http-task","version":"v1"}','{"id":"task-http","version":"v1"}','op',now()-interval '1 second',1,'pending',NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestReviewChecksOriginalCallAndReceipt(t *testing.T) {
	for _, tc := range []struct{ name, damage string }{
		{"call digest", `UPDATE run_events SET payload=payload-'digest' WHERE kind='execution_call_recorded'`},
		{"unexpected fact field", `UPDATE run_events SET payload=jsonb_set(payload,'{fact,unexpected}','true') WHERE kind='execution_receipt_recorded'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := reviewRecoveryDB(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			store := Runs{DB: db}
			call := contract.ExecutionCall{
				RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "op",
				RequestID: "post", Action: contract.ActionStart, Deadline: time.Now().UTC().Add(time.Second),
				Provider: contract.Ref{ID: "http-task", Version: "v1"},
				Executor: contract.Ref{ID: "task-http", Version: "v1"}, BindingDigest: "binding",
			}
			if err := store.RecordCall(ctx, call); err != nil {
				t.Fatal(err)
			}
			lost := contract.ReceiptFact{Call: call, ResultID: "lost", Delivery: contract.DispatchUnknown,
				ObservedAt: time.Now().UTC(), ErrorCode: "deadline_exceeded"}
			if err := store.RecordReceipt(ctx, lost); err != nil {
				t.Fatal(err)
			}
			req := ReviewRequest{Operation: "op"}
			if err := db.QueryRowContext(ctx, "SELECT seq FROM run_events WHERE kind='execution_receipt_recorded'").Scan(&req.Seq); err != nil {
				t.Fatal(err)
			}
			first, err := store.AcceptReview(ctx, "run", "original", req)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.ExecContext(ctx, tc.damage); err != nil {
				t.Fatal(err)
			}
			restarted := Runs{DB: db}
			if got, err := restarted.AcceptReview(ctx, "run", "original", req); err != nil || got != first {
				t.Fatalf("lost original acceptance: %+v %v", got, err)
			}
			if _, err = restarted.AcceptReview(ctx, "run", "new", req); !errors.Is(err, ErrReviewEvidence) {
				t.Fatalf("damaged evidence accepted: %v", err)
			}
			var keys int
			if err = db.QueryRowContext(ctx, "SELECT count(*) FROM requests WHERE operation='reconcile'").Scan(&keys); err != nil || keys != 1 {
				t.Fatalf("review keys=%d err=%v", keys, err)
			}
		})
	}
}

func TestReviewCommitChecksOriginalRelease(t *testing.T) {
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
	call := contract.ExecutionCall{
		RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "op",
		RequestID: "post", Action: contract.ActionStart, Deadline: time.Now().UTC().Add(time.Minute),
		Provider: contract.Ref{ID: "http-task", Version: "v1"},
		Executor: contract.Ref{ID: "task-http", Version: "v1"}, BindingDigest: "binding",
	}
	must(store.RecordCall(ctx, call))
	must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "no-send", Delivery: contract.NotDispatched,
		ErrorCode: "deadline_exceeded", ObservedAt: time.Now().UTC()}))
	v, err := store.AcceptReview(ctx, "run", "key", ReviewRequest{Operation: "op", Seq: 2})
	must(err)
	confirmed := v
	confirmed.State = "confirmed"
	ensurePending := func() {
		t.Helper()
		if err := store.FinishReview(ctx, confirmed); !errors.Is(err, ErrReleaseUnconfirmed) {
			t.Fatalf("confirmed without release: %v", err)
		}
		if got, err := store.Review(ctx, v.Run, v.ID); err != nil || got != v {
			t.Fatalf("lost pending review: %+v %v", got, err)
		}
	}
	ensurePending()
	must(store.CompleteTrafficStep(ctx, TrafficCompletion{RunID: "run", StepKey: "step", AttemptID: "attempt",
		FailureCode: "deadline_exceeded", FinishedAt: time.Now().UTC()}))
	_, err = db.ExecContext(ctx, `INSERT INTO evaluations VALUES('run',true,'eval');
	INSERT INTO run_events(run_id,seq,kind,occurred_at,payload)
	SELECT 'run',max(seq)+1,'run_finished',now(),'{"status":"failed","evaluation_id":"eval"}' FROM run_events;
	UPDATE runs SET status='failed',finished_at=now(),slot_released_at=now(),cleanup='{"reclaimed":true}',
		outcome_event_seq=(SELECT max(seq) FROM run_events);
	INSERT INTO artifact_uses(run_id) VALUES('run')`)
	must(err)
	ensurePending()
	_, err = db.ExecContext(ctx, "UPDATE artifact_uses SET released_at=now() WHERE run_id='run'")
	must(err)
	must(store.FinishReview(ctx, confirmed))
	must(store.FinishReview(ctx, confirmed))
	if got, err := store.Review(ctx, v.Run, v.ID); err != nil || got != confirmed {
		t.Fatalf("confirmed review: %+v %v", got, err)
	}
}

func TestHTTPTaskReviewBudget(t *testing.T) {
	db := reviewRecoveryDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store := Runs{DB: db}
	call := contract.ExecutionCall{RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "op", RequestID: "post", Action: contract.ActionStart, Deadline: time.Now().UTC().Add(time.Second),
		Provider: contract.Ref{ID: "http-task", Version: "v1"}, Executor: contract.Ref{ID: "task-http", Version: "v1"}, BindingDigest: "binding"}
	var last contract.ReceiptFact
	record := func(f contract.ReceiptFact) ReviewRequest {
		t.Helper()
		f.Call = call
		must(store.RecordCall(ctx, call))
		f.ObservedAt = time.Now().UTC().Add(-time.Second)
		f.ResultID = "response"
		must(store.RecordReceipt(ctx, f))
		last = f
		req := ReviewRequest{Operation: "op"}
		must(db.QueryRowContext(ctx, "SELECT seq FROM run_events WHERE kind='execution_receipt_recorded' AND internal_request_id=$1", call.RequestID).Scan(&req.Seq))
		return req
	}
	lost := record(contract.ReceiptFact{Delivery: contract.DispatchUnknown, ErrorCode: "deadline_exceeded"})
	first, err := store.AcceptReview(ctx, "run", "first", lost)
	must(err)
	call.RequestID, call.Action, call.Handle = "running", contract.ActionInspect, "op"
	live := record(contract.ReceiptFact{Delivery: contract.Dispatched, Snapshot: &contract.OperationSnapshot{RemoteStatus: "running"}})
	merged, err := store.AcceptReview(ctx, "run", "second", live)
	must(err)
	if merged != first || first.State != "pending" {
		t.Fatalf("in-flight review changed: %+v %+v", first, merged)
	}

	// The original worker did not commit a result before its deadline.
	expired := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	_, err = db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{deadline}',to_jsonb($1::timestamptz)) WHERE kind='review_accepted'`, expired)
	must(err)
	old := first
	old.Deadline = expired
	replay := Runs{DB: db}
	live.Note = "same evidence after restart"
	repeat, err := replay.AcceptReview(ctx, "run", "alias", live)
	must(err)
	if repeat != old {
		t.Fatalf("duplicate renewed expired check: %+v", repeat)
	}
	// A new transport result ID alone is not a new observation.
	last.ResultID = "transport-redelivery"
	must(store.RecordReceipt(ctx, last))
	duplicate := ReviewRequest{Operation: "op"}
	must(db.QueryRowContext(ctx, "SELECT seq FROM run_events WHERE kind='execution_receipt_recorded' AND result_id=$1", last.ResultID).Scan(&duplicate.Seq))
	again, err := replay.AcceptReview(ctx, "run", "other-result-id", duplicate)
	must(err)
	if again != old {
		t.Fatalf("transport redelivery renewed budget: %+v", again)
	}
	call.RequestID = "exited"
	exited := record(contract.ReceiptFact{Delivery: contract.Dispatched, Snapshot: &contract.OperationSnapshot{RemoteStatus: "succeeded", Exited: true, CleanupPending: true}})
	// Interrupt admission between the request and event writes. No orphan
	// key may block a new worker retrying the exact submission.
	_, err = db.ExecContext(ctx, "ALTER TABLE run_events ADD CONSTRAINT interrupted CHECK (kind <> 'review_accepted') NOT VALID")
	must(err)
	if _, err = replay.AcceptReview(ctx, "run", "fresh", exited); err == nil {
		t.Fatal("interrupted admission succeeded")
	}
	_, err = db.ExecContext(ctx, "ALTER TABLE run_events DROP CONSTRAINT interrupted")
	must(err)
	fresh := concurrentReview(t, ctx, db, exited)
	if fresh.ID == old.ID || !fresh.Deadline.After(time.Now()) || fresh.State != "pending" {
		t.Fatalf("new exit evidence consumed by expired review: %+v", fresh)
	}
	// A replay of an older key may be the latest *event*, but must not
	// divert a different fact from the active round.
	repeat, err = replay.AcceptReview(ctx, "run", "old-key-after-fresh", lost)
	must(err)
	if repeat != old {
		t.Fatalf("old fact attached to new review: %+v", repeat)
	}
	call.RequestID = "later"
	later := record(contract.ReceiptFact{Delivery: contract.Dispatched, Snapshot: &contract.OperationSnapshot{RemoteStatus: "succeeded", Exited: true, CleanupPending: true}})
	// An unreadable old budget must not block an independent, valid review.
	const oldBudget = `UPDATE run_events SET payload=jsonb_set(payload,'{deadline}',to_jsonb($2::text))
	 WHERE kind='review_accepted' AND payload->>'reconcile_id'=$1`
	_, err = db.ExecContext(ctx, oldBudget, old.ID, "broken")
	must(err)
	next, err := store.AcceptReview(ctx, "run", "later", later)
	must(err)
	if next != fresh {
		t.Fatalf("old duplicate displaced active review: %+v %+v", next, fresh)
	}
	_, err = db.ExecContext(ctx, oldBudget, old.ID, expired.Format(time.RFC3339Nano))
	must(err)
	old.State, old.Gap = "needs_review", "review_deadline_elapsed"
	must(store.FinishReview(ctx, old))
	must(replay.FinishReview(ctx, old))
	got, err := store.AcceptReview(ctx, "run", "first", lost)
	must(err)
	if got != old {
		t.Fatalf("late completion changed original key: %+v", got)
	}
	pending, err := replay.OutstandingReviews(ctx)
	must(err)
	if len(pending) != 1 || pending[0].ID != fresh.ID || !pending[0].Deadline.Equal(fresh.Deadline) {
		t.Fatalf("restart lost fresh review: %+v", pending)
	}
	if _, err := replay.Review(ctx, "other", fresh.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-run lookup: %v", err)
	}
}

func concurrentReview(t *testing.T, ctx context.Context, db *sql.DB, req ReviewRequest) ReviewResult {
	t.Helper()
	type response struct {
		value ReviewResult
		err   error
	}
	// Hold the Run lock until both real admission transactions have
	// requested their own SELECT FOR UPDATE on this schema's runs table.
	block, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer block.Rollback()
	if _, err = block.ExecContext(ctx, "SELECT run_id FROM runs WHERE run_id='run' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	results := make(chan response, 2)
	for _, key := range []string{"fresh", "fresh-alias"} {
		go func() {
			value, err := (Runs{DB: db}).AcceptReview(ctx, "run", key, req)
			results <- response{value, err}
		}()
	}
	for {
		var waiting int
		err = block.QueryRowContext(ctx, `SELECT count(*) FROM pg_locks
 WHERE locktype='relation' AND relation='runs'::regclass AND database=(SELECT oid FROM pg_database WHERE datname=current_database())
 AND mode='RowShareLock' AND granted AND pid<>pg_backend_pid()`).Scan(&waiting)
		if err != nil || waiting == 2 {
			break
		}
		select {
		case failed := <-results:
			_ = block.Rollback()
			<-results
			t.Fatalf("review escaped original Run lock: %+v", failed)
		case <-time.After(5 * time.Millisecond):
		}
	}
	releaseErr := block.Rollback()
	a, b := <-results, <-results
	if err != nil || releaseErr != nil {
		t.Fatal(errors.Join(err, releaseErr))
	}
	if a.err != nil || b.err != nil || a.value != b.value {
		t.Fatalf("concurrent submissions diverged: %+v %+v", a, b)
	}
	return a.value
}

func TestHTTPTaskReviewRestartBinding(t *testing.T) {
	db := reviewRecoveryDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	store := Runs{DB: db}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().UTC().Add(10 * time.Second).Truncate(time.Microsecond)
	broken := []string{
		"changed_operation", "extended_deadline", "missing_key", "missing_event", "malformed_budget",
		"closed_then_pending", "missing_state", "unknown_state", "conflicting_finish", "invalid_finish",
		"orphan_confirmation", "null_case",
	}
	for i, id := range append([]string{"valid", "closed"}, broken...) {
		for j, key := range []string{"first", "alias"} {
			request := id + "-" + key
			exec(`INSERT INTO requests(request_id,operation,idem_key,run_id,operation_id,reconcile_id) VALUES($1,'reconcile',$1,'run','op',$2)`, request, id)
			exec(`INSERT INTO run_events(run_id,seq,kind,internal_request_id,payload)
   VALUES ('run',$1,'review_accepted',$2,jsonb_build_object('operation_id','op','state','pending','reconcile_id',$3::text,'deadline',$4::timestamptz))`, 1+i*2+j, request, id, deadline)
		}
	}
	exec(`UPDATE run_events SET payload=jsonb_set(payload,'{operation_id}','"other"') WHERE internal_request_id='changed_operation-first'`)
	exec(`UPDATE run_events SET payload=jsonb_set(payload,'{deadline}',to_jsonb($1::timestamptz)) WHERE internal_request_id='extended_deadline-alias'`, deadline.Add(time.Minute))
	exec(`UPDATE run_events SET payload=jsonb_set(payload,'{deadline}','"invalid"') WHERE internal_request_id='malformed_budget-first'`)
	exec(`UPDATE run_events SET payload=jsonb_set(payload,'{deadline}',to_jsonb($1::text)) WHERE internal_request_id='valid-alias'`, deadline.In(time.FixedZone("east", 8*3600)).Format(time.RFC3339Nano))
	exec(`DELETE FROM requests WHERE request_id='missing_key-first'`)
	exec(`DELETE FROM run_events WHERE internal_request_id='missing_event-first'`)
	exec(`UPDATE run_events SET payload=jsonb_set(payload,'{state}','"already_closed"') WHERE payload->>'reconcile_id'='closed'`)
	exec(`UPDATE run_events SET payload=jsonb_set(payload,'{recovery_id}','null') WHERE internal_request_id='null_case-first'`)
	exec(`UPDATE run_events SET payload=jsonb_set(payload,'{state}','"already_closed"') WHERE internal_request_id='closed_then_pending-first'`)
	exec(`UPDATE run_events SET payload=payload-'state' WHERE internal_request_id='missing_state-first'`)
	exec(`UPDATE run_events SET payload=jsonb_set(payload,'{state}','"invalid"') WHERE internal_request_id='unknown_state-first'`)
	exec(`UPDATE run_events SET payload=jsonb_set(payload,'{state}','"confirmed"') WHERE internal_request_id='orphan_confirmation-alias'`)
	exec(`INSERT INTO run_events(run_id,seq,kind,payload)
	 SELECT 'run',100+n,'review_finished',jsonb_build_object('operation_id','op','reconcile_id',id,'deadline',$1::timestamptz,'state',state)
	 FROM (VALUES (1,'conflicting_finish','confirmed'),(2,'conflicting_finish','needs_review'),(3,'invalid_finish','pending')) AS f(n,id,state)`, deadline)

	if got, err := store.Review(ctx, "run", "closed"); err != nil || got.State != "already_closed" || got.Deadline != deadline {
		t.Fatalf("closed review must remain readable: %+v %v", got, err)
	}
	for _, id := range broken {
		if _, err := store.Review(ctx, "run", id); err == nil || errors.Is(err, sql.ErrNoRows) {
			t.Errorf("broken ledger %s read as valid or absent: %v", id, err)
		}
	}
	pending, err := store.OutstandingReviews(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].ID != "valid" || pending[0].Operation != "op" || pending[0].Deadline != deadline {
		t.Fatalf("restart scheduled unverified review: %+v", pending)
	}
}
