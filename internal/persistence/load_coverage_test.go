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

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestInterventionUsesFrozenAdapter(t *testing.T) {
	for _, tc := range []struct {
		name string
		step planner.ExecutionStep
		want bool
	}{
		{"new capability", planner.ExecutionStep{Capability: contract.Ref{ID: "fault.custom", Version: "v1"}, AdapterContract: contract.Ref{ID: capability.LatencyAdapter, Version: "v1"}}, true},
		{"old plan without adapter", planner.ExecutionStep{Capability: capability.NetworkLatencyRef}, true},
		{"explicit different adapter", planner.ExecutionStep{Capability: capability.NetworkLatencyRef, AdapterContract: contract.Ref{ID: capability.HTTPTaskAdapter, Version: "v1"}}, false},
		{"unrecognized adapter version", planner.ExecutionStep{Capability: capability.NetworkLatencyRef, AdapterContract: contract.Ref{ID: capability.LatencyAdapter, Version: "v2"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchesReportAdapter(tc.step, capability.LatencyAdapter, capability.NetworkLatencyRef); got != tc.want {
				t.Fatalf("adapter match = %t, want %t", got, tc.want)
			}
		})
	}
}

// Exercise the actual window journal, independent request/receipt writes and
// terminal report read. Only connection-local tables exist on this search path.
type coverageFixture struct {
	store              Runs
	first, recovery    contract.LoadObservation
	step, fault        planner.ExecutionStep
	intent             capability.HTTPLoadIntent
	fact               trafficStepFact
	launch, inspection contract.ExecutionCall
}

func TestTerminalLoadCoverage(t *testing.T) {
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
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(stmt string, args ...any) { t.Helper(); _, err := db.ExecContext(ctx, stmt, args...); must(err) }
	exec(`CREATE TEMP TABLE runs(run_id text, finished_at timestamptz, stop_requested boolean);
	CREATE TEMP TABLE step_runs(run_id text, step_key text, status text, ended_at timestamptz);
	CREATE TEMP TABLE attempts(run_id text, step_key text, attempt_id text, operation_id text, binding_digest text, intent jsonb,
		external_handle jsonb, deadline_at timestamptz DEFAULT now(), external_idem_key text, operation_type text DEFAULT 'start',
		status text DEFAULT 'running', provider_ref jsonb DEFAULT '{}', executor_ref jsonb DEFAULT '{}', binding jsonb DEFAULT '{}', attempt_no int DEFAULT 1);
	CREATE TEMP TABLE artifact_uses(run_id text, step_key text, attempt_id text, released_at timestamptz, release_reason jsonb);
	CREATE TEMP TABLE run_events(run_id text, seq bigint, step_key text, attempt_id text, kind text, occurred_at timestamptz, observed_at timestamptz, payload jsonb, internal_request_id text, result_id text);
	INSERT INTO runs VALUES('r',NULL,false);
	INSERT INTO step_runs VALUES('r','load','running',NULL)`)
	reader := contract.ObservationBinding{Source: contract.Ref{ID: "counter", Version: "1"}, Scope: "sample", Digest: "frozen", BudgetMS: 200}
	intent := capability.HTTPLoadIntent{Reader: reader, Source: contract.Ref{ID: "meter", Version: "1"}, Metric: "endpoint_request_starts", Method: "POST", Endpoint: "http://fixture.invalid", Controls: capability.LoadControls{WindowMS: 500, StableMS: 500, MaxAgeMS: 2000, MinStartsPerSecond: 1, StopErrorBPS: 1000}}
	start := time.Now().UTC().Truncate(time.Millisecond).Add(-3 * time.Second)
	payload, err := json.Marshal(intent)
	must(err)
	step := planner.ExecutionStep{ID: "load", Capability: contract.Ref{ID: "load.custom", Version: "v1"},
		AdapterContract: contract.Ref{ID: capability.HTTPLoadAdapter, Version: "v1"}, Intent: payload}
	step.Binding.ContractDigest = "binding"
	exec(`INSERT INTO attempts VALUES('r','load','a','original','binding',
	jsonb_build_object('intent',jsonb_build_object('recorded_at',$1::timestamptz,'payload',$2::jsonb)),
	'"handle"',now()+interval '1 minute')`, start, string(payload))
	store := Runs{DB: db}
	origin := contract.LoadOrigin{RunID: "r", StepKey: "load", AttemptID: "a", OperationID: "original", Source: intent.Source, Metric: intent.Metric, Method: intent.Method, Endpoint: intent.Endpoint}
	window := func(offset time.Duration) contract.LoadObservation {
		end := start.Add(offset + 500*time.Millisecond)
		return contract.LoadObservation{Origin: origin, Start: start.Add(offset), End: end, ReceivedAt: end, Starts: 4, Responses: 4, Covered: true}
	}
	first := window(0)
	must(store.RecordLoadWindow(ctx, first))
	t.Run("shifted_gap", func(t *testing.T) {
		if err := store.RecordLoadWindow(ctx, window(750*time.Millisecond)); !errors.Is(err, ErrReceiptConflict) {
			t.Errorf("misaligned window: %v", err)
		}
	})
	if t.Failed() {
		return
	}
	collect := func(w contract.LoadObservation, key string) {
		c := contract.CollectCall{Action: contract.ActionCollect, ID: "collect-" + key, Request: key, Binding: reader, Run: "r", Step: "load", Attempt: "a", Original: "original", Start: w.Start, End: w.End, Deadline: time.Now().UTC().Add(2 * time.Second)}
		must(store.RecordCollection(ctx, c))
		must(store.ValidateCollection(ctx, c))
		count := int64(4)
		o := contract.Observation{Source: reader.Source.ID, Version: reader.Source.Version, Scope: reader.Scope, Run: c.Run, Step: c.Step, Attempt: c.Attempt, Original: c.Original, Start: w.Start, End: w.End, Count: &count}
		must(store.FinishCollection(ctx, c, contract.CollectReceipt{ID: c.ID, Request: key, Read: true, Observation: &o}))
	}
	collect(first, "before")
	f := coverageFixture{store: store, first: first, recovery: window(500 * time.Millisecond), step: step, intent: intent}
	f.seedRemoval(ctx, must, exec, collect)
	f.checkRestart(t, ctx)
	check := f.checkEvidence(t, ctx)
	checkCoverageGaps(t, check)
	f.checkDelivery(t, ctx, check)
}

func (f *coverageFixture) seedRemoval(ctx context.Context, must func(error), exec func(string, ...any), collect func(contract.LoadObservation, string)) {
	db, store, start := f.store.DB, f.store, f.first.Start
	exec(`INSERT INTO attempts(run_id,step_key,attempt_id,operation_id,binding_digest,external_idem_key,external_handle,binding,provider_ref,executor_ref)
	VALUES('r','fault','inject','rule','fault-binding','original','"original"','{"handle_scope":"proxy-rule"}',
		'{"id":"toxiproxy","version":"v1"}','{"id":"proxy-http","version":"v1"}')`)
	recovery := f.recovery
	removed := recovery.Start.Add(-time.Nanosecond)
	inspection := contract.ExecutionCall{RunID: "r", StepKey: "fault", AttemptID: "inject", OperationID: "rule",
		Provider: contract.Ref{ID: "toxiproxy", Version: "v1"}, Executor: contract.Ref{ID: "proxy-http", Version: "v1"},
		Action: contract.ActionInspect, RequestID: "inspect", BindingDigest: "fault-binding", Handle: "original"}
	tx, err := db.BeginTx(ctx, nil)
	must(err)
	defer tx.Rollback()
	launch := inspection
	launch.Action, launch.RequestID, launch.Handle = contract.ActionStart, "launch", ""
	ack := contract.ReceiptFact{Call: launch, Delivery: contract.Dispatched, ResultID: "created", StartHandle: "original", ObservedAt: removed}
	absence := contract.ReceiptFact{Call: inspection, Delivery: contract.Dispatched, ResultID: "absent", ObservedAt: removed,
		Snapshot: &contract.OperationSnapshot{RemoteStatus: capability.ProxyRuleAbsent}}
	must(appendExecutionEvent(ctx, tx, launch, executionCallEvent, "", removed, map[string]any{"call": launch}))
	must(appendExecutionEvent(ctx, tx, launch, executionReceiptEvent, ack.ResultID, removed, map[string]any{"fact": ack}))
	must(appendExecutionEvent(ctx, tx, inspection, executionCallEvent, "", removed, map[string]any{"call": inspection}))
	must(appendExecutionEvent(ctx, tx, inspection, executionReceiptEvent, absence.ResultID, removed, map[string]any{"fact": absence}))
	must(appendExecutionEvent(ctx, tx, inspection, "proxy_removal_confirmed", "", removed, map[string]any{
		"creation_evidence_request_id": "launch", "absence_check": inspection, "confirmed_at": removed,
	}))
	must(tx.Commit())
	must(store.RecordLoadWindow(ctx, recovery))
	collect(recovery, "after")
	exec(`UPDATE runs SET finished_at=now()`)
	fault := planner.ExecutionStep{ID: "fault", Intent: json.RawMessage(`{"load_step":"load","recovery_ms":500}`)}
	fault.Binding.ContractDigest = inspection.BindingDigest
	fact := trafficStepFact{Latency: &LatencyEvidence{RemovedAt: recovery.Start, StableStart: start, StableEnd: recovery.End, WindowStart: recovery.Start, WindowEnd: recovery.End}}
	f.launch, f.inspection, f.fault, f.fact = launch, inspection, fault, fact
}

func (f coverageFixture) checkRestart(t *testing.T, ctx context.Context) {
	db, recovery, fact := f.store.DB, f.recovery, f.fact
	t.Run("restart", func(t *testing.T) {
		completion := TrafficCompletion{RunID: "r", StepKey: "fault", AttemptID: "inject", Latency: fact.Latency, FinishedAt: recovery.End}
		for _, valid := range []bool{true, false} {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if !valid {
				if _, err := tx.ExecContext(ctx, `UPDATE run_events SET internal_request_id='other' WHERE kind='proxy_removal_confirmed'`); err != nil {
					t.Fatal(err)
				}
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO attempts(run_id,step_key,attempt_id,operation_id,binding_digest,external_idem_key) VALUES('z','other','extra','another','digest','key');
 INSERT INTO run_events(run_id,kind,observed_at) VALUES('z','run_stop_requested',now())`)
			if err != nil {
				t.Fatal(err)
			}
			batch, err := batchRecoveryAttempts(ctx, tx, []string{"r", "z"})
			if err != nil || len(batch) != 3 || batch[0].StopRequestedAt != nil || batch[2].RunID != "z" || batch[2].StopRequestedAt == nil {
				t.Fatalf("recovery batch: %v %+v", err, batch)
			}
			attempts, err := listRecoveryAttempts(ctx, tx, "r")
			if err != nil || len(attempts) != 2 || attempts[0].StepKey != "fault" || attempts[0].IdentityConflict || attempts[0].Reclaimed != valid {
				t.Fatalf("restart with valid proof=%v: %+v, %v", valid, attempts, err)
			}
			if err := verifyTrafficBoundary(ctx, tx, completion); (err == nil) != valid {
				t.Fatalf("completion with valid proof=%v: %v", valid, err)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
		}
	})
}

type coverageCheck func(*testing.T, string, bool)

func (f coverageFixture) checkEvidence(t *testing.T, ctx context.Context) coverageCheck {
	db, step, fault, fact, recovery := f.store.DB, f.step, f.fault, f.fact, f.recovery
	intent, payload := f.intent, step.Intent
	check := func(t *testing.T, change string, ok bool) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if change != "" {
			if _, err = tx.ExecContext(ctx, change); err != nil {
				t.Fatal(err)
			}
		}
		report, err := freezeIntervention(ctx, tx, "r", map[string]planner.ExecutionStep{"load": step, "fault": fault}, map[string]string{"load": "a", "fault": "inject"}, fault, fact)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			if report.Windows.Status != "verified" || report.Windows.Rates == nil || report.Windows.Count != 2 || !report.RecoveryEnd.Equal(recovery.End) || !report.RemovalConfirmedAt.Equal(recovery.Start) {
				t.Errorf("lost verified coverage: %+v", report.Windows)
			}
		} else if report.Windows.Status != "unverified" || report.Windows.Rates != nil || !report.RecoveryEnd.IsZero() || !report.StableStart.IsZero() {
			t.Errorf("published incomplete recovery: %+v", report.Windows)
		}
	}
	t.Run("complete", func(t *testing.T) { check(t, "", true) })
	t.Run("creation_proved_by_match_after_timeout", func(t *testing.T) {
		check(t, `UPDATE run_events SET seq=seq+1 WHERE seq>5;
			INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,internal_request_id,payload)
			SELECT run_id,6,step_key,attempt_id,kind,'delete',jsonb_build_object('call',
				(payload->'call')||'{"request_id":"delete","action":"stop","handle":"original"}'::jsonb)
			FROM run_events WHERE kind='execution_call_recorded' AND internal_request_id='launch';
			UPDATE run_events SET internal_request_id='delete',payload=jsonb_build_object('fact',jsonb_build_object(
				'call',(SELECT payload->'call' FROM run_events WHERE seq=6),
				'result_id','created','delivery','unknown','error_code','deadline_exceeded',
				'snapshot',jsonb_build_object('ProxyRuleMatchedAt',observed_at))) WHERE result_id='created';
			UPDATE run_events SET payload=jsonb_set(payload,'{creation_evidence_request_id}','"delete"') WHERE kind='proxy_removal_confirmed'`, true)
	})
	t.Run("straddling_removal", func(t *testing.T) {
		fact.Latency.RemovedAt = recovery.Start.Add(time.Nanosecond)
		defer func() { fact.Latency.RemovedAt = recovery.Start }()
		check(t, "", false)
	})
	t.Run("original_stream_only", func(t *testing.T) {
		intent.Reader = contract.ObservationBinding{}
		plain, err := json.Marshal(intent)
		if err != nil {
			t.Fatal(err)
		}
		step.Intent = plain
		defer func() { step.Intent = payload }()
		check(t, `DELETE FROM run_events WHERE kind LIKE 'collect_%';
			UPDATE attempts SET intent=intent #- '{intent,payload,observation_reader}'`, true)
	})
	return check
}

func checkCoverageGaps(t *testing.T, check coverageCheck) {
	for name, change := range map[string]string{
		"foreign_creation_provider": `UPDATE run_events SET payload=jsonb_set(payload,'{call,provider,id}','"other"')
			WHERE internal_request_id='launch' AND kind='execution_call_recorded';
			UPDATE run_events SET payload=jsonb_set(payload,'{fact,call,provider,id}','"other"') WHERE result_id='created'`,
		"foreign_creation_tool": `UPDATE run_events SET payload=jsonb_set(payload,'{call,tool}','{"id":"other","version":"v1"}')
			WHERE internal_request_id='launch' AND kind='execution_call_recorded';
			UPDATE run_events SET payload=jsonb_set(payload,'{fact,call,tool}','{"id":"other","version":"v1"}') WHERE result_id='created'`,
		"unconfirmed_creation":  `UPDATE run_events SET payload=payload #- '{fact,start_handle}' WHERE result_id='created'`,
		"invalid_timestamp":     `UPDATE run_events SET payload=jsonb_set(payload,'{confirmed_at}','"broken"') WHERE kind='proxy_removal_confirmed'`,
		"no_creation_receipt":   `DELETE FROM run_events WHERE result_id='created'`,
		"no_inspection_receipt": `DELETE FROM run_events WHERE result_id='absent'`,
		"no_new_inspection":     `UPDATE run_events SET seq=100 WHERE result_id='created'`,
		"delete_only":           `UPDATE run_events SET payload=jsonb_set(payload,'{fact,snapshot,RemoteStatus}','"proxy_delete_accepted"') WHERE result_id='absent'`,
		"missing_removal":       `DELETE FROM run_events WHERE kind='proxy_removal_confirmed'`,
		"late_removal":          `UPDATE run_events SET seq=100 WHERE kind='proxy_removal_confirmed'`,
		"foreign_removal":       `UPDATE run_events SET payload=jsonb_set(payload,'{absence_check,binding_digest}','"other"') WHERE kind='proxy_removal_confirmed'`,
		"wrong_handle":          `UPDATE run_events SET payload=jsonb_set(payload,'{absence_check,handle}','"other"') WHERE kind='proxy_removal_confirmed'`,
		"wrong_inspection":      `UPDATE run_events SET internal_request_id='wrong' WHERE kind='proxy_removal_confirmed'`,
		"future_removal":        `UPDATE run_events SET observed_at=now() WHERE kind='proxy_removal_confirmed'`,
		"duplicate_removal":     `INSERT INTO run_events SELECT run_id,100,step_key,attempt_id,kind,occurred_at,observed_at,payload,internal_request_id,result_id FROM run_events WHERE kind='proxy_removal_confirmed'`,
		"early_recovery":        `UPDATE run_events SET seq=100 WHERE kind='execution_call_recorded' AND internal_request_id='launch'`,
		"no_start":              `DELETE FROM run_events WHERE kind='execution_call_recorded' AND internal_request_id='launch'`,
		"wrong_start":           `UPDATE run_events SET attempt_id='earlier' WHERE kind='execution_call_recorded' AND internal_request_id='launch'`,
		"wrong_operation":       `UPDATE run_events SET payload=jsonb_set(payload,'{call,operation_id}','"other"') WHERE kind='execution_call_recorded' AND internal_request_id='launch'`,
		"after_start": `UPDATE run_events SET seq=CASE WHEN kind='execution_call_recorded' THEN 4 ELSE 5 END
			WHERE (kind='execution_call_recorded' AND internal_request_id='launch') OR (kind='collect_result' AND internal_request_id='before')`,
		"expired_request": `UPDATE run_events SET payload=jsonb_set(payload,'{deadline}',payload->'window_end') WHERE kind IN ('collect_requested','collect_dispatched')`,
		"wrong_dispatch":  `UPDATE run_events SET payload=jsonb_set(payload,'{binding,scope}','"other"') WHERE kind='collect_dispatched'`,
		"wrong_result":    `UPDATE run_events SET result_id='other' WHERE kind='collect_result'`,
		"out_of_order":    `UPDATE run_events SET seq=100 WHERE kind='collect_requested' AND internal_request_id='before'`,
		"duplicate":       `INSERT INTO run_events SELECT run_id,100,step_key,attempt_id,kind,occurred_at,observed_at,payload,internal_request_id,result_id FROM run_events WHERE kind='collect_result' AND internal_request_id='after'`,
		"no_request":      `DELETE FROM run_events WHERE kind='collect_requested' AND internal_request_id='before'`,
		"no_dispatch":     `DELETE FROM run_events WHERE kind='collect_dispatched' AND internal_request_id='after'`,
		"wrong_attempt":   `UPDATE run_events SET payload=jsonb_set(payload,'{observation,attempt_id}','"other"') WHERE kind='collect_result'`,
		"zero":            `UPDATE run_events SET payload=jsonb_set(payload,'{observation,request_count}','0') WHERE kind='collect_result'`,
		"timeout":         `UPDATE run_events SET payload=payload||'{"gap":"observation_timeout_or_cancelled"}' WHERE kind='collect_result'`,
		"wrong_window":    `UPDATE run_events SET payload=jsonb_set(payload,'{observation,window_start}',payload#>'{observation,window_end}') WHERE kind='collect_result'`,
	} {
		t.Run(name, func(t *testing.T) { check(t, change, false) })
	}
}

func (f coverageFixture) checkDelivery(t *testing.T, ctx context.Context, check coverageCheck) {
	db, store, first := f.store.DB, f.store, f.first
	launch, inspection := f.launch, f.inspection
	t.Run("duplicate_delivery", func(t *testing.T) {
		// Competing deliveries of a sealed interval must not create a new
		// observation or counter request, even after the Run has finished.
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- store.RecordLateLoadWindow(ctx, first) }()
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
		conflict := first
		conflict.Starts++
		if err := store.RecordLateLoadWindow(ctx, conflict); !errors.Is(err, ErrReceiptConflict) {
			t.Errorf("accepted a conflicting count: %v", err)
		}
		var windows, requests int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE kind IN ('load_observation','load_observation_late')),
			count(*) FILTER (WHERE kind='collect_requested') FROM run_events`).Scan(&windows, &requests); err != nil {
			t.Fatal(err)
		}
		if windows != 2 || requests != 2 {
			t.Errorf("duplicate delivery changed totals: windows=%d requests=%d", windows, requests)
		}
		check(t, "", true)
	})
	t.Run("interrupted", func(t *testing.T) {
		if _, err := db.ExecContext(ctx, `DELETE FROM run_events WHERE kind='collect_result' AND internal_request_id='after'`); err != nil {
			t.Fatal(err)
		}
		check(t, "", false)
		for range 2 {
			if err := store.CloseInterruptedCollections(ctx, "r"); err != nil {
				t.Fatal(err)
			}
		}
		check(t, "", false)
		var gaps int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM run_events WHERE payload->>'gap'='observation_interrupted'`).Scan(&gaps); err != nil {
			t.Fatal(err)
		}
		if gaps != 1 {
			t.Fatal("restart gaps", gaps)
		}
	})
	t.Run("commit_retry", func(t *testing.T) {
		// Lose the first acknowledgement, then retry the same original inspection.
		decide := func([]ProxyEvent) (string, error) { return launch.RequestID, nil }
		if _, err := db.ExecContext(ctx, `DELETE FROM run_events WHERE kind='proxy_removal_confirmed'`); err != nil {
			t.Fatal(err)
		}
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- store.RecordProxyRemoval(ctx, inspection, decide) }()
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
		result, err := db.ExecContext(ctx, `UPDATE run_events SET internal_request_id='other' WHERE kind='proxy_removal_confirmed'`)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("expected one committed decision, got %d: %v", n, err)
		}
		if err := store.RecordProxyRemoval(ctx, inspection, decide); !errors.Is(err, ErrReceiptConflict) {
			t.Errorf("corrupt decision reused: %v", err)
		}
	})
}
