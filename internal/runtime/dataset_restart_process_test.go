package runtime

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// The collector reads a fixture summary. The writer exits after the real
// proof commits, leaving no in-memory artifact or ledger for Sweep.
type processRecoveryStore struct {
	trafficRecoveryFixture
	loadPublicationStore
}

func (*processRecoveryStore) UnfinishedTrafficSteps(context.Context, string) (map[string]bool, error) {
	return map[string]bool{"load": true}, nil
}

func TestDatasetSummaryProcessRestart(t *testing.T) {
	dsn := os.Getenv("PG_V3_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test database configuration")
	}
	schema, root := os.Getenv("PG_TEST_SUMMARY_SCHEMA"), os.Getenv("PG_TEST_SUMMARY_ROOT")
	writer := schema != ""
	if !writer {
		schema = "summary_" + strings.ToLower(rand.Text())
		root = t.TempDir()
	}
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	payload := datasetSummaryPayload(t)
	if writer {
		writeBeforeInterruption(t, ctx, db, root, payload)
		return
	}
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		clean, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.ExecContext(clean, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	seedSummaryAttempt(t, ctx, db, payload)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDatasetSummaryProcessRestart$")
	cmd.Env = append(os.Environ(), "PG_TEST_SUMMARY_SCHEMA="+schema, "PG_TEST_SUMMARY_ROOT="+root)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 73 {
		t.Fatalf("writer did not reach committed proof: %v %s", err, out)
	}
	checkRestartedSummary(t, ctx, db, root, payload)
}

func datasetSummaryPayload(t *testing.T) json.RawMessage {
	t.Helper()
	var i capability.HTTPLoadIntent
	if err := json.Unmarshal(loadSummaryIntent(t), &i); err != nil {
		t.Fatal(err)
	}
	i.DatasetStep = "generate"
	i.Sample = contract.Ref{ID: "sample", Version: "2"}
	data, err := json.Marshal(i)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func seedSummaryAttempt(t *testing.T, ctx context.Context, db *sql.DB, payload json.RawMessage) {
	t.Helper()
	_, err := db.ExecContext(ctx, `
 CREATE TABLE runs(run_id text, plan_id text, finished_at timestamptz, artifact_retention_ms bigint);
 CREATE TABLE plans(plan_id text,snapshot jsonb);
 CREATE TABLE step_runs(run_id text,step_key text,ended_at timestamptz);
 CREATE TABLE attempts(run_id text,step_key text,attempt_id text,operation_id text,operation_type text,external_handle jsonb,binding_digest text,intent jsonb);
 CREATE TABLE run_events(run_id text, seq bigint,step_key text,attempt_id text,kind text,occurred_at timestamptz,observed_at timestamptz,payload jsonb,PRIMARY KEY(run_id,seq));
 CREATE TABLE artifacts(artifact_id text,file_id text,version bigint,kind text,schema_version text,original_name text,
 body_key text,sha256 text,size_bytes bigint,published_at timestamptz,availability text,request_digest text,
 producer_run text,producer_step text,producer_attempt text,producer_output text,fact_id text,requested_file_id text,
 upload_project_id text,upload_key text,expires_at timestamptz,retained boolean default false,source_ref jsonb);
 CREATE UNIQUE INDEX output_identity ON artifacts(producer_attempt,producer_output,fact_id) WHERE producer_attempt IS NOT NULL;
 INSERT INTO runs VALUES('run','plan',NULL,60000);
 INSERT INTO step_runs VALUES('run','load',NULL);
 INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,payload) VALUES
 ('run',1,'load','a','execution_receipt_recorded','{"fact":{"delivery":"dispatched","call":{"operation_id":"op",
 "action":"inspect","handle":"local"},"snapshot":{"Exited":true,"Reclaimed":true,"ExitCode":0}}}');`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `WITH plan AS (
 INSERT INTO plans VALUES('plan',jsonb_set('{"steps":[{"id":"load","binding":{"contract_digest":"frozen"}}]}','{steps,0,intent}',$1::jsonb)))
 INSERT INTO attempts VALUES('run','load','a','op','start','"local"','frozen',
 jsonb_set('{"intent":{"run_id":"run","step_key":"load","attempt_id":"a","operation_id":"op","action":"start","binding_digest":"frozen"}}','{intent,payload}',$1::jsonb))`, string(payload))
	if err != nil {
		t.Fatal(err)
	}
}

func summaryStore(t *testing.T, db *sql.DB, root string) (*artifact.Lifecycle, *artifact.Publisher) {
	t.Helper()
	local, err := artifact.OpenLocalStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	index := persistence.ArtifactIndex{DB: db}
	pub, err := artifact.NewPublisher(local, index)
	if err != nil {
		t.Fatal(err)
	}
	life, err := artifact.NewLifecycle(pub, index)
	if err != nil {
		t.Fatal(err)
	}
	return life, pub
}

func writeBeforeInterruption(t *testing.T, ctx context.Context, db *sql.DB, root string, payload json.RawMessage) {
	t.Helper()
	life, pub := summaryStore(t, db, root)
	rt := TrafficRuntime{Store: persistence.Runs{DB: db}, Lifecycle: life, LoadCollector: provider.K6Collector{Executor: &loadPublication{}, Artifacts: pub}}
	op := contract.OperationIntent{RunID: "run", StepKey: "load", AttemptID: "a", OperationID: "op", Action: contract.ActionStart, BindingDigest: "frozen", Payload: payload}
	ref := executor.ProcessRef{RunID: "run", AttemptID: "a", OperationID: "op", Handle: "local"}
	err := rt.finishLoadSummary(ctx, op, ref, &persistence.TrafficCompletion{}, func() error {
		// Interrupt without unwinding the writer or committing the terminal step.
		os.Exit(73)
		return nil
	})
	t.Fatalf("summary not sealed: %v", err)
}

func checkRestartedSummary(t *testing.T, ctx context.Context, db *sql.DB, root string, payload json.RawMessage) {
	t.Helper()
	life, _ := summaryStore(t, db, root)
	index := persistence.ArtifactIndex{DB: db}
	rec, err := index.Lookup(ctx, artifact.PublicationIdentity{AttemptID: "a", OutputSlot: "summary"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "objects", rec.Body.Key+".body")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	gen := planner.ExecutionStep{ID: "generate", Capability: capability.GeneratorRef, AdapterContract: originalSteps.adapters[capability.GeneratorRef], Binding: recoveryTestBinding()}
	gen.Binding.ProviderImplementation = contract.Ref{ID: capability.GeneratorImplementation, Version: "v1"}
	load := planner.ExecutionStep{ID: "load", Capability: capability.HTTPLoadRef, AdapterContract: originalSteps.adapters[capability.HTTPLoadRef], Binding: recoveryTestBinding(), Intent: payload,
		Inputs: map[string]scenario.Source{"sample": {Artifact: &contract.Ref{ID: "sample", Version: "2"}}, "dataset": {Step: "generate", Output: "dataset"}}}
	load.Binding.ProviderImplementation = contract.Ref{ID: capability.K6Implementation, Version: "v1"}
	attempt := contract.RecoveryAttempt{RunID: "run", StepKey: "load", AttemptID: "a", OperationID: "op", OperationType: "start", StartRecorded: true, Handle: "local", Reclaimed: true,
		BindingDigest: load.Binding.ContractDigest, Provider: load.Binding.ProviderImplementation, Executor: load.Binding.ExecutorImplementation}
	pending := []contract.RecoveryRun{{RunID: "run", PlanID: "plan", Status: "running", TerminalIncomplete: true, Attempts: []contract.RecoveryAttempt{attempt}}}
	ledger := &processRecoveryStore{loadPublicationStore: persistence.Runs{DB: db}}
	releases := 0
	recovery := TrafficRecovery{Plans: frozenPolicyPlan{gen, load}, Store: ledger, Lifecycle: life, ReleaseOriginal: func(a contract.RecoveryAttempt) error {
		if a.OperationID != "op" || a.Handle != "local" {
			t.Fatal("released another operation")
		}
		releases++
		return nil
	}}
	for _, mode := range []string{"missing", "corrupt", "restored"} {
		switch mode {
		case "missing":
			err = os.Remove(path)
		case "corrupt":
			err = os.WriteFile(path, []byte("broken"), 0600)
		case "restored":
			err = os.WriteFile(path, original, 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
		err = recovery.Sweep(ctx, pending)
		if mode != "restored" {
			if err == nil || releases != 0 || len(ledger.steps) != 0 || ledger.finished {
				t.Fatalf("%s allowed release: %v", mode, err)
			}
			var state string
			if readErr := db.QueryRowContext(ctx, "SELECT availability FROM artifacts").Scan(&state); readErr != nil || state != mode {
				t.Fatalf("expected %s, got %s: %v (sweep: %v)", mode, state, readErr, err)
			}
			continue
		}
		if err != nil || releases != 1 || !ledger.finished || len(ledger.steps) != 1 || ledger.steps[0].Output != rec.Ref || ledger.steps[0].FailureCode != "recovery_result_unconfirmed" {
			t.Fatalf("original summary not recovered: %v releases=%d steps=%+v", err, releases, ledger.steps)
		}
	}
	var proofs, files int
	if err := db.QueryRowContext(ctx, `SELECT count(*),(SELECT count(*) FROM artifacts) FROM run_events WHERE kind='load_summary_verified'`).Scan(&proofs, &files); err != nil || proofs != 1 || files != 1 {
		t.Fatalf("proofs=%d files=%d err=%v", proofs, files, err)
	}
}
