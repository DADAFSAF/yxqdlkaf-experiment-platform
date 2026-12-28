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

// Exercise the actual window journal, independent request/receipt writes and
// terminal report read. Only connection-local tables exist on this search path.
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
	CREATE TEMP TABLE attempts(run_id text, step_key text, attempt_id text, operation_id text, binding_digest text, intent jsonb, external_handle text, deadline_at timestamptz);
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
	'handle',now()+interval '1 minute')`, start, string(payload))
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
	exec(`INSERT INTO attempts(run_id,step_key,attempt_id,operation_id,binding_digest)
	VALUES('r','fault','inject','rule','fault-binding');
	INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,internal_request_id,payload)
	SELECT 'r',max(seq)+1,'fault','inject','execution_call_recorded','launch',
	'{"call":{"action":"start","request_id":"launch","run_id":"r","step_key":"fault","attempt_id":"inject","operation_id":"rule","binding_digest":"fault-binding"}}' FROM run_events`)
	recovery := window(500 * time.Millisecond)
	must(store.RecordLoadWindow(ctx, recovery))
	collect(recovery, "after")
	exec(`UPDATE runs SET finished_at=now()`)
	fault := planner.ExecutionStep{ID: "fault", Intent: json.RawMessage(`{"load_step":"load","recovery_ms":500}`)}
	fact := trafficStepFact{Latency: &LatencyEvidence{StableStart: start, StableEnd: recovery.End, WindowStart: recovery.Start, WindowEnd: recovery.End}}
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
		report, err := freezeIntervention(ctx, tx, "r", map[string]planner.ExecutionStep{"load": step}, map[string]string{"load": "a", "fault": "inject"}, fault, fact)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			if report.Windows.Status != "verified" || report.Windows.Rates == nil || report.Windows.Count != 2 || !report.RecoveryEnd.Equal(recovery.End) {
				t.Errorf("lost verified coverage: %+v", report.Windows)
			}
		} else if report.Windows.Status != "unverified" || report.Windows.Rates != nil || !report.RecoveryEnd.IsZero() || !report.StableStart.IsZero() {
			t.Errorf("published incomplete recovery: %+v", report.Windows)
		}
	}
	t.Run("complete", func(t *testing.T) { check(t, "", true) })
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
	for name, change := range map[string]string{
		"early_recovery":  `UPDATE run_events SET seq=100 WHERE kind='execution_call_recorded'`,
		"no_start":        `DELETE FROM run_events WHERE kind='execution_call_recorded'`,
		"wrong_start":     `UPDATE run_events SET attempt_id='earlier' WHERE kind='execution_call_recorded'`,
		"wrong_operation": `UPDATE run_events SET payload=jsonb_set(payload,'{call,operation_id}','"other"') WHERE kind='execution_call_recorded'`,
		"after_start": `UPDATE run_events SET seq=CASE WHEN kind='execution_call_recorded' THEN 4 ELSE 5 END
			WHERE kind='execution_call_recorded' OR (kind='collect_result' AND internal_request_id='before')`,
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
}
