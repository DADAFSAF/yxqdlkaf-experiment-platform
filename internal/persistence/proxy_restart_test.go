package persistence

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

const proxyRestartSchema = "PG_V3_TEST_PROXY_RESTART_SCHEMA"

// No in-memory state from the recording process can supply the release time.
func readRemovalAfterRestart(t *testing.T, ctx context.Context, schema string) {
	t.Helper()
	cfg, err := pgx.ParseConfig(os.Getenv("PG_V3_TEST_DATABASE_URL"))
	if err != nil || !regexp.MustCompile("^review_[0-9a-f]{32}$").MatchString(schema) {
		t.Fatal("invalid private restart database")
	}
	cfg.RuntimeParams["search_path"] = schema
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	attempts, err := (Runs{DB: db}).RecoveryAttempts(ctx, "proxy")
	if err != nil || len(attempts) != 1 {
		t.Fatalf("restart scan: %d attempts, %v", len(attempts), err)
	}
	var stamp string
	if err := db.QueryRowContext(ctx, `SELECT payload->>'confirmed_at' FROM run_events WHERE run_id='proxy' AND kind='proxy_removal_confirmed'`).Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	a := attempts[0]
	if a.IdentityConflict || !a.Reclaimed || a.ReleaseObservedAt == nil || a.ReleaseObservedAt.UTC().Format(time.RFC3339Nano) != stamp {
		t.Fatal("restart did not preserve the committed removal timestamp")
	}
}

func TestProxyRemovalRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if schema := os.Getenv(proxyRestartSchema); schema != "" {
		readRemovalAfterRestart(t, ctx, schema)
		return
	}
	db := reviewRecoveryDB(t)
	store := Runs{DB: db}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := db.ExecContext(ctx, `INSERT INTO runs(run_id,status,stop_requested) VALUES('proxy','running',false);
	INSERT INTO step_runs(run_id,step_key,status) VALUES('proxy','delay','running');
	INSERT INTO attempts(run_id,step_key,attempt_id,operation_id,binding_digest,binding,operation_type,
		provider_ref,executor_ref,external_idem_key,deadline_at,attempt_no,status)
	VALUES('proxy','delay','inject','rule','binding','{"handle_scope":"proxy-rule"}','start',
		'{"id":"toxiproxy","version":"v1"}','{"id":"proxy-http","version":"v1"}','original',now()+interval '1 minute',1,'running')`)
	must(err)
	call := contract.ExecutionCall{RequestID: "create", Action: contract.ActionStart, RunID: "proxy", StepKey: "delay",
		AttemptID: "inject", OperationID: "rule", BindingDigest: "binding", Deadline: time.Now().UTC().Add(time.Minute),
		Provider: contract.Ref{ID: capability.ToxiproxyImplementation, Version: "v1"}, Executor: contract.Ref{ID: capability.ProxyExecutor, Version: "v1"}}
	must(store.RecordCall(ctx, call))
	must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "created", StartHandle: "original", Delivery: contract.Dispatched, ObservedAt: time.Now().UTC()}))
	call.RequestID, call.Action, call.Handle = "inspect", contract.ActionInspect, "original"
	// The check may arrive in local time even though the journal stores UTC.
	call.Deadline = call.Deadline.In(time.FixedZone("UTC+8", 8*60*60))
	must(store.RecordCall(ctx, call))
	must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "absent", Delivery: contract.Dispatched, ObservedAt: time.Now().UTC(),
		Snapshot: &contract.OperationSnapshot{RemoteStatus: capability.ProxyRuleAbsent}}))
	decide := func([]ProxyEvent) (string, error) { return "create", nil }
	record := func(ctx context.Context) error { return store.RecordProxyRemoval(ctx, call, decide) }
	confirmRemovalConcurrently(t, ctx, store, record)
	var schema string
	var confirmations, finished int
	must(db.QueryRowContext(ctx, `SELECT current_schema(),count(*) FILTER(WHERE kind='proxy_removal_confirmed'),
		count(*) FILTER(WHERE kind='step_finished') FROM run_events WHERE run_id='proxy'`).Scan(&schema, &confirmations, &finished))
	if confirmations != 1 || finished != 0 {
		t.Fatalf("confirmations=%d finished=%d", confirmations, finished)
	}
	binary, err := os.Executable()
	must(err)
	cmd := exec.CommandContext(ctx, binary, "-test.run=^TestProxyRemovalRestart$")
	cmd.Env = append(os.Environ(), proxyRestartSchema+"="+schema)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fresh reader: %v %s", err, output)
	}

	// An observation of the original rule after the independent read invalidates
	// the old proof, even though its original request and receipt still exist.
	call.RequestID = "later"
	must(store.RecordCall(ctx, call))
	must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "present", Delivery: contract.Dispatched, ObservedAt: time.Now().UTC(),
		Snapshot: &contract.OperationSnapshot{RemoteStatus: capability.ProxyRulePresent}}))
	attempts, err := store.RecoveryAttempts(ctx, "proxy")
	must(err)
	if len(attempts) != 1 || attempts[0].Reclaimed || attempts[0].ReleaseObservedAt != nil {
		t.Fatal("later positive observation left old proof usable")
	}
	// A DELETE acknowledgement is still insufficient. Only a new inspection
	// can confirm cleanup for this sighting, independently of the first one.
	call.RequestID, call.Action = "delete-again", contract.ActionStop
	must(store.RecordCall(ctx, call))
	must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "accepted", Delivery: contract.Dispatched, ObservedAt: time.Now().UTC(),
		Snapshot: &contract.OperationSnapshot{RemoteStatus: capability.ProxyDeleteAccepted}}))
	attempts, err = store.RecoveryAttempts(ctx, "proxy")
	must(err)
	if len(attempts) != 1 || attempts[0].Reclaimed {
		t.Fatal("delete acknowledgement treated as removal")
	}
	call.RequestID, call.Action = "inspect-again", contract.ActionInspect
	must(store.RecordCall(ctx, call))
	must(store.RecordReceipt(ctx, contract.ReceiptFact{Call: call, ResultID: "absent-again", Delivery: contract.Dispatched, ObservedAt: time.Now().UTC(),
		Snapshot: &contract.OperationSnapshot{RemoteStatus: capability.ProxyRuleAbsent}}))
	if err := record(ctx); !errors.Is(err, ErrReceiptConflict) {
		t.Fatalf("accepted evidence from before last sighting: %v", err)
	}
	must(store.RecordProxyRemoval(ctx, call, func([]ProxyEvent) (string, error) { return "later", nil }))
	attempts, err = store.RecoveryAttempts(ctx, "proxy")
	must(err)
	if len(attempts) != 1 || !attempts[0].Reclaimed || attempts[0].ReleaseObservedAt == nil {
		t.Fatal("new absence check did not restore a verified release")
	}
	must(store.CompleteTrafficStep(ctx, TrafficCompletion{RunID: "proxy", StepKey: "delay", AttemptID: "inject",
		FailureCode: "recovery_load_unverified", FinishedAt: time.Now().UTC(), Latency: &LatencyEvidence{RemovedAt: *attempts[0].ReleaseObservedAt}}))
	must(db.QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE kind='proxy_removal_confirmed'),
		count(*) FILTER(WHERE kind='step_finished' AND payload#>>'{result,failure_code}'='recovery_load_unverified')
		FROM run_events WHERE run_id='proxy'`).Scan(&confirmations, &finished))
	if confirmations != 2 || finished != 1 {
		t.Fatalf("expected one decision per sighting and one failed step: %d, %d", confirmations, finished)
	}
}

// Hold the Run lock on a third connection until both writers are waiting.
func confirmRemovalConcurrently(t *testing.T, ctx context.Context, store Runs, record func(context.Context) error) {
	t.Helper()
	var writers sync.WaitGroup
	defer writers.Wait()
	block, err := store.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer block.Rollback()
	if _, err := block.ExecContext(ctx, "SELECT run_id FROM runs WHERE run_id='proxy' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	err = record(short)
	stop()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked confirmation: %v", err)
	}
	results := make(chan error, 2)
	for range 2 {
		writers.Go(func() { results <- record(ctx) })
	}
	for {
		var waiting int
		err := block.QueryRowContext(ctx, `SELECT count(DISTINCT pid) FROM pg_locks WHERE relation='runs'::regclass
			AND database=(SELECT oid FROM pg_database WHERE datname=current_database())
			AND mode='RowShareLock' AND granted AND pid<>pg_backend_pid()`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting == 2 {
			break
		}
		select {
		case err := <-results:
			t.Fatalf("confirmation escaped original Run lock: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err := block.Rollback(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
}
