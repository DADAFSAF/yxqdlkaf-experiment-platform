package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestTaskReceiptSeparatesExitFromRelease(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name                           string
		status                         string
		action                         contract.Action
		delivery                       contract.Delivery
		handle, code                   string
		exit, released, pending, valid bool
	}{
		{"running", "running", contract.ActionInspect, contract.Dispatched, "job", "", false, false, false, true},
		{"pending", "failed", contract.ActionInspect, contract.Dispatched, "job", "", true, false, true, true},
		{"released", "succeeded", contract.ActionInspect, contract.Dispatched, "job", "", true, true, false, true},
		{"cancelled", "cancelled", contract.ActionInspect, contract.Dispatched, "job", "", true, true, false, true},
		{"stop_ack", "succeeded", contract.ActionStop, contract.Dispatched, "job", "", true, true, false, false},
		{"lookup", "succeeded", contract.ActionInspect, contract.Dispatched, "lookup:op", "", true, true, false, false},
		{"ambiguous", "succeeded", contract.ActionInspect, contract.DispatchUnknown, "job", "", true, true, false, false},
		{"error", "succeeded", contract.ActionInspect, contract.Dispatched, "job", "deadline_exceeded", true, true, false, false},
		{"still_running", "running", contract.ActionInspect, contract.Dispatched, "job", "", true, true, false, false},
		{"not_terminal", "pending", contract.ActionInspect, contract.Dispatched, "job", "", true, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := contract.ExecutionCall{RequestID: "req", RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "op", Action: tc.action,
				Provider: contract.Ref{ID: "http-task", Version: "v1"}, Executor: contract.Ref{ID: "task-http", Version: "v1"}, BindingDigest: "digest", Deadline: now, Handle: tc.handle}
			snapshot := contract.OperationSnapshot{RemoteStatus: tc.status, Exited: tc.exit, Reclaimed: tc.released, CleanupPending: tc.pending}
			err := validateReceipt(contract.ReceiptFact{Call: call, ResultID: "result", ObservedAt: now, ErrorCode: tc.code, Delivery: tc.delivery, Snapshot: &snapshot})
			if (err == nil) != tc.valid {
				t.Errorf("want valid=%t, got %v", tc.valid, err)
			}
		})
	}
}

// Exercise receipt transactions only, on connection-local tables.
func TestHTTPTaskEffectTime(t *testing.T) {
	dsn := os.Getenv("PG_V3_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL test database")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test database configuration")
	}
	cfg.RuntimeParams["search_path"] = "pg_temp"
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	_, err = db.ExecContext(ctx, `CREATE TEMP TABLE runs(run_id text, status text, finished_at timestamptz, stop_requested boolean, started_at timestamptz,outcome_reason text);
 CREATE TEMP TABLE step_runs(run_id text, step_key text, status text, ended_at timestamptz,effective_at timestamptz,ready_at timestamptz);
 CREATE TEMP TABLE attempts(run_id text, step_key text, attempt_id text, operation_id text, binding_digest text, binding jsonb, external_handle jsonb, operation_type text,provider_ref jsonb, executor_ref jsonb,external_idem_key text,deadline_at timestamptz,attempt_no int,status text);
 CREATE TEMP TABLE run_events(run_id text, seq bigint, step_key text, attempt_id text, kind text, occurred_at timestamptz, observed_at timestamptz, payload jsonb, internal_request_id text, result_id text)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"http-task", "http-task-lookup", "interrupted_ack"} {
		t.Run(name, func(t *testing.T) {
			scope := name
			if name == "interrupted_ack" {
				scope = "http-task-lookup"
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			exec := func(q string, args ...any) { t.Helper(); _, err := db.ExecContext(ctx, q, args...); must(err) }
			exec("INSERT INTO runs VALUES($1,'needs_review',NULL,false,NULL,NULL)", name)
			exec("INSERT INTO step_runs VALUES($1,'step','pending',NULL,NULL,NULL)", name)
			exec(`INSERT INTO attempts VALUES($1,'step','attempt','op','binding',jsonb_build_object('handle_scope',$2::text),NULL,'start',
   '{"id":"http-task","version":"v1"}','{"id":"task-http","version":"v1"}','op',now()-interval '1 second',1,'pending')`, name, scope)
			store := Runs{DB: db}
			now := time.Now().UTC().Truncate(time.Microsecond)
			call := contract.ExecutionCall{RunID: name, StepKey: "step", AttemptID: "attempt", OperationID: "op", RequestID: "post", Action: contract.ActionStart, Deadline: now.Add(10 * time.Second),
				Provider: contract.Ref{ID: "http-task", Version: "v1"}, Executor: contract.Ref{ID: "task-http", Version: "v1"}, BindingDigest: "binding"}
			must(store.RecordCall(ctx, call))
			if name == "interrupted_ack" {
				exec("UPDATE runs SET status='accepted' WHERE run_id=$1", name)
				fact := contract.ReceiptFact{Call: call, ResultID: "returned", ObservedAt: now, Delivery: contract.Dispatched, StartHandle: "job"}
				// A failed projection must not leave an orphan handle or receipt.
				exec("ALTER TABLE step_runs ADD CONSTRAINT interrupt_write CHECK(run_id<>'interrupted_ack' OR effective_at IS NULL)")
				if err := store.RecordReceipt(ctx, fact); err == nil {
					t.Fatal("forced write interruption was ignored")
				}
				exec("ALTER TABLE step_runs DROP CONSTRAINT interrupt_write")
				var clean bool
				must(db.QueryRowContext(ctx, `SELECT a.external_handle IS NULL AND r.started_at IS NULL
     AND NOT EXISTS(SELECT FROM run_events WHERE run_id=$1 AND kind='execution_receipt_recorded')
     FROM runs r JOIN attempts a USING(run_id) WHERE run_id=$1`, name).Scan(&clean))
				if !clean {
					t.Fatal("incomplete transaction survived")
				}
				replay := Runs{DB: db}
				results := make(chan error, 2)
				for range 2 {
					go func() { results <- replay.RecordReceipt(ctx, fact) }()
				}
				must(errors.Join(<-results, <-results))
				must(replay.MarkTrafficStepStarted(ctx, contract.OperationIntent{RunID: name, StepKey: call.StepKey, AttemptID: call.AttemptID, OperationID: call.OperationID}))
				var correct bool
				must(db.QueryRowContext(ctx, `SELECT r.started_at=$2 AND s.effective_at=$2 AND s.ready_at IS NULL
     AND r.status='running' AND s.status='running'
     AND (SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='execution_receipt_recorded')=1
     FROM runs r JOIN step_runs s USING(run_id) WHERE run_id=$1`, name, now).Scan(&correct))
				if !correct {
					t.Fatal("duplicate receipt changed the first effect or published readiness")
				}
				return
			}
			// Only a cleanup query or manual review proves the lost start.
			must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "returned", ObservedAt: now, Delivery: contract.DispatchUnknown, ErrorCode: "deadline_exceeded"}))
			call.RequestID, call.Action, call.Handle, call.WaitFailure = "inspect", contract.ActionInspect, "op", "task_wait_timeout"
			snapshot := &contract.OperationSnapshot{RemoteStatus: "running"}
			if scope == "http-task-lookup" {
				call.Handle = "lookup:op"
				snapshot = &contract.OperationSnapshot{ResolvedHandle: "job"}
			}
			must(store.RecordCall(ctx, call))
			check := func(want *time.Time) {
				t.Helper()
				var ok bool
				must(db.QueryRowContext(ctx, `SELECT r.status='needs_review' AND r.outcome_reason='task_wait_timeout'
     AND s.status='pending' AND s.ready_at IS NULL AND s.ended_at IS NULL
     AND r.started_at IS NOT DISTINCT FROM $2::timestamptz AND s.effective_at IS NOT DISTINCT FROM $2::timestamptz
     FROM runs r JOIN step_runs s USING(run_id) WHERE r.run_id=$1`, name, want).Scan(&ok))
				if !ok {
					t.Fatalf("start evidence time must be %v without releasing review or publishing readiness", want)
				}
			}
			check(nil)
			fact := contract.ReceiptFact{Call: call, ResultID: "returned", ObservedAt: now.Add(time.Microsecond), Delivery: contract.Dispatched, Snapshot: snapshot}
			foreign := fact
			foreign.Call.OperationID = "different"
			if scope == "http-task-lookup" {
				foreign.Call.Handle = "lookup:different"
			} else {
				foreign.Call.Handle = "different"
			}
			if err := store.RecordReceipt(ctx, foreign); !errors.Is(err, ErrReceiptConflict) {
				t.Fatal(err)
			}
			check(nil)
			must(store.RecordReceipt(ctx, fact))
			check(&fact.ObservedAt)
			store = Runs{DB: db}
			must(store.RecordReceipt(ctx, fact))
			if scope == "http-task-lookup" {
				call.Handle = "job"
			}
			call.RequestID = "exit"
			must(store.RecordCall(ctx, call))
			must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "returned", ObservedAt: now.Add(2 * time.Microsecond), Delivery: contract.Dispatched,
				Snapshot: &contract.OperationSnapshot{RemoteStatus: "succeeded", Exited: true, CleanupPending: true}}))
			check(&fact.ObservedAt)
			pending, err := store.RecoveryAttempts(ctx, name)
			must(err)
			if len(pending) != 1 || !pending[0].ExitObserved || pending[0].Reclaimed || pending[0].ReleaseObservedAt != nil || pending[0].WaitFailure != "task_wait_timeout" {
				t.Fatalf("exit without release closed original task: %+v", pending)
			}
			call.RequestID = "released"
			must(store.RecordCall(ctx, call))
			must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "returned", ObservedAt: now.Add(3 * time.Microsecond), Delivery: contract.Dispatched,
				Snapshot: &contract.OperationSnapshot{RemoteStatus: "succeeded", Exited: true, Reclaimed: true}}))
			check(&fact.ObservedAt)
			attempts, err := store.RecoveryAttempts(ctx, name)
			must(err)
			if len(attempts) != 1 || !attempts[0].Reclaimed || attempts[0].IdentityConflict || attempts[0].WaitFailure != "task_wait_timeout" {
				t.Fatalf("lost original wait decision: %+v", attempts)
			}
		})
	}
}

func TestScoringSourceRequiresCommittedOriginal(t *testing.T) {
	dsn := os.Getenv("PG_V3_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL test database")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test database configuration")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TEMP TABLE run_events(run_id text,step_key text,attempt_id text,kind text,payload jsonb,internal_request_id text,result_id text)")
	r := Runs{DB: db}
	intent := contract.OperationIntent{RunID: "r", StepKey: "judge", AttemptID: "scoring", Binding: []byte(`{"score_from":{"step":"a","output":"records"}}`), ModelReservation: &contract.ModelReservation{First: "judge", Scores: "a"}}
	setEvidence := func(digest string) {
		raw, err := json.Marshal(map[string]any{"body": map[string]any{"score_evidence": contract.ScoreEvidence{Run: "r", Step: "a", Attempt: "original", Task: "job", Records: contract.RecordEvidence{Status: "available", Digest: digest}}}})
		if err != nil {
			t.Fatal(err)
		}
		intent.Payload = raw
	}
	setEvidence("same")
	if err := r.validateScoringSource(ctx, intent); !errors.Is(err, ErrReceiptConflict) {
		t.Fatal(err)
	}
	exec(`INSERT INTO run_events VALUES ('r','a','original','step_finished','{"status":"succeeded","result":{"remote_task":{"step_key":"a","task_id":"job","status":"succeeded","facts":{"records":{"status":"available","sha256":"same"}}}}}',NULL,NULL)`)
	if err := r.validateScoringSource(ctx, intent); err != nil {
		t.Fatal(err)
	}
	exec(`CREATE TEMP TABLE attempts(run_id text,step_key text,attempt_id text,operation_id text,status text,external_handle jsonb,binding jsonb,intent jsonb,binding_digest text,external_idem_key text,request_spec jsonb,request_spec_digest text)`)
	t.Run("recorded_allowance", func(t *testing.T) {
		start := intent
		start.Action, start.OperationID, start.BindingDigest = contract.ActionStart, "scoring-op", "digest"
		start.Provider = contract.Ref{ID: "http-task", Version: "v1"}
		start.Executor = contract.Ref{ID: "task-http", Version: "v1"}
		start.Deadline = time.Now().Add(time.Minute).UTC()
		start.ModelReservation.PerStep = 1
		audit := (contract.StartCall{RequestID: "call", Intent: start}).ExecutionCall()
		payload, err := dispatchPayload(audit)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]any{"intent": start})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO attempts VALUES ('r','judge','scoring','scoring-op','intent_recorded',NULL,$1::jsonb,$2::jsonb,'digest',NULL,NULL,NULL)`, string(start.Binding), string(raw)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO run_events VALUES ('r','judge','scoring','execution_call_recorded',$1::jsonb,'call',NULL)`, payload); err != nil {
			t.Fatal(err)
		}
		if err := r.ValidateStartDispatch(ctx, start, audit); err != nil {
			t.Fatal(err)
		}
		start.ModelReservation.PerStep = 2
		if err := r.ValidateStartDispatch(ctx, start, audit); !errors.Is(err, ErrReceiptConflict) {
			t.Fatalf("changed allowance: %v", err)
		}
	})
	exec("ALTER TABLE run_events ADD COLUMN seq bigint")
	exec("UPDATE run_events SET seq=1")
	exec("CREATE TEMP TABLE evidence(run_id text,step_key text,attempt_id text,evidence_id text,artifact_id text,source_ref jsonb)")
	exec("CREATE TEMP TABLE artifacts(artifact_id text, producer_run text,producer_step text,producer_attempt text,producer_output text,file_id text,version bigint)")
	t.Run("report_refused_scoring", func(t *testing.T) {
		exec("INSERT INTO attempts(run_id,step_key,attempt_id,status) VALUES ('r','judge','refused','not_dispatched')")
		exec(`INSERT INTO run_events(run_id,step_key,attempt_id,kind,payload,seq) VALUES ('r','judge','refused','step_finished','{"status":"failed","result":{"failure_code":"step_not_dispatched"}}',2)`)
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		judging := planner.ExecutionStep{ID: "judge", Binding: planner.ExecutionBinding{ScoreFrom: &planner.ScoreSource{Step: "a", Output: "records", Optional: true}, RecordAssertion: &contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "v1", Field: "items", Required: []string{"yes"}}}}
		report, _, err := trafficEvaluationInputs(ctx, tx, "r", false, planner.Execution{Steps: []planner.ExecutionStep{judging}})
		if err != nil || len(report.Assertions) != 1 || report.Assertions[0].UnavailableReason != "scoring_not_dispatched" || report.RunStatus != "completed" {
			t.Fatalf("unexpected report: %+v %v", report, err)
		}
	})
	t.Run("stale_source", func(t *testing.T) {
		exec(`UPDATE run_events SET payload=jsonb_set(jsonb_set(payload,'{result,remote_task,attempt_id}','"older"'),
			'{result,remote_task,facts,real_model_calls}','1')
			WHERE step_key='a' AND kind='step_finished'`)
		defer exec(`UPDATE run_events SET payload=payload #- '{result,remote_task,attempt_id}' #- '{result,remote_task,facts,real_model_calls}'
			WHERE step_key='a' AND kind='step_finished'`)
		if err := r.validateScoringSource(ctx, intent); !errors.Is(err, ErrReceiptConflict) {
			t.Errorf("old observation authorized scoring: %v", err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		source := planner.ExecutionStep{ID: "a", Limits: map[string]int64{"model_calls": 2},
			Binding: planner.ExecutionBinding{RecordAssertion: &contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "v1", Field: "items", Required: []string{"yes"}}}}
		report, _, err := trafficEvaluationInputs(ctx, tx, "r", false, planner.Execution{
			ModelBudget: &planner.ModelBudget{Limit: 2}, Steps: []planner.ExecutionStep{source},
		})
		if err != nil || len(report.Remote) != 0 || len(report.Assertions) != 1 || report.Assertions[0].UnavailableReason != "attempt_mismatch" ||
			report.ModelUsage == nil || report.ModelUsage.Confirmed != 0 || report.ModelUsage.Held != 2 {
			t.Fatalf("stale task included in report: %+v %v", report, err)
		}
	})
	t.Run("ambiguous_source", func(t *testing.T) {
		exec(`INSERT INTO run_events(run_id,step_key,attempt_id,kind,payload,seq)
			SELECT run_id,step_key,attempt_id,kind,payload,3 FROM run_events WHERE step_key='a' AND kind='step_finished'`)
		defer exec("DELETE FROM run_events WHERE step_key='a' AND seq=3")
		if err := r.validateScoringSource(ctx, intent); !errors.Is(err, ErrReceiptConflict) {
			t.Fatalf("ambiguous step authorized scoring: %v", err)
		}
	})
	setEvidence("from-another-attempt")
	if err := r.validateScoringSource(ctx, intent); !errors.Is(err, ErrReceiptConflict) {
		t.Fatal(err)
	}
}
