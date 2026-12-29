package persistence

import (
	"errors"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestLoadSummaryRecoveryIdentity(t *testing.T) {
	db := reviewRecoveryDB(t)
	ctx := t.Context()
	change := func(sql string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	change(`
 ALTER TABLE runs ADD COLUMN artifact_retention_ms bigint;
 CREATE TABLE artifacts(file_id text, version bigint, kind text, schema_version text, original_name text,
 body_key text, sha256 text, size_bytes bigint, published_at timestamptz, availability text, request_digest text,
 producer_run text, producer_step text, producer_attempt text, producer_output text, fact_id text, requested_file_id text,
 upload_project_id text, upload_key text, expires_at timestamptz, retained boolean default false, source_ref jsonb);
 UPDATE runs SET plan_id='plan';
 INSERT INTO plans VALUES ('plan','{"steps":[{"id":"step","binding":{"contract_digest":"binding"},"intent":{"dataset_step":"generate"}}]}');
 UPDATE attempts SET external_handle='"local"',intent='{"intent":{"run_id":"run","step_key":"step","attempt_id":"attempt",
 "operation_id":"op","binding_digest":"binding","action":"start","payload":{"dataset_step":"generate"}}}';
 INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,payload) VALUES
 ('run',1,'step','attempt','execution_receipt_recorded','{"fact":{"delivery":"dispatched","call":{"operation_id":"op",
 "action":"inspect","handle":"local"},"snapshot":{"Exited":true,"Reclaimed":true,"ExitCode":0}}}');`)
	runs := Runs{DB: db}
	a := contract.RecoveryAttempt{RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "op", Handle: "local", BindingDigest: "binding"}
	check := func(label string, want error) {
		t.Helper()
		got, required, err := runs.OriginalLoadSummary(ctx, a)
		if !errors.Is(err, want) || want != nil && got.Ref.Valid() || want == nil && (!required || got.Ref != (contract.Ref{ID: "file", Version: "7"})) {
			t.Errorf("%s: ref=%v required=%t error=%v", label, got.Ref, required, err)
		}
	}
	check("not yet published", artifact.ErrNotIndexed)
	change(`INSERT INTO artifacts(file_id,version,kind,schema_version,original_name,body_key,sha256,size_bytes,published_at,
 availability,request_digest,producer_run,producer_step,producer_attempt,producer_output,fact_id)
 VALUES ('file',7,'load-summary','v1','summary.json','body','sha',18,now(),'available','digest','run','step','attempt','summary','')`)
	check("interrupted before proof", nil)
	change(`INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,payload) VALUES
 ('run',2,'step','attempt','load_summary_verified','{"operation_id":"op","file_id":"file","version":"7","sha256":"sha","size_bytes":18,"request_digest":"digest"}')`)
	db.SetMaxIdleConns(0)
	check("sealed original", nil)
	for _, state := range []string{"missing", "corrupt", "cleanup_pending", "expired", "excluded_from_backup"} {
		change("UPDATE artifacts SET availability='" + state + "'")
		if state == "missing" || state == "corrupt" {
			check("producer recheck "+state, nil)
		} else {
			check("unrecoverable "+state, ErrReceiptConflict)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		completion := TrafficCompletion{RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID, Slot: "summary", Output: contract.Ref{ID: "file", Version: "7"}}
		err = verifySummaryCompletion(ctx, tx, completion)
		if rollbackErr := tx.Rollback(); rollbackErr != nil || !errors.Is(err, ErrReceiptConflict) {
			t.Fatalf("%s completion: %v rollback: %v", state, err, rollbackErr)
		}
	}
	change("UPDATE artifacts SET availability='available'")
	change("UPDATE artifacts SET version=8")
	check("substituted version", ErrReceiptConflict)
	change("UPDATE artifacts SET version=7,sha256='other'")
	check("changed contents", ErrReceiptConflict)
	change(`UPDATE artifacts SET sha256='sha';
 UPDATE attempts SET intent=jsonb_set(intent,'{intent,operation_id}','"other"')`)
	check("different original operation", ErrReceiptConflict)
	change(`UPDATE attempts SET intent=jsonb_set(intent,'{intent,operation_id}','"op"'); DELETE FROM artifacts`)
	check("missing sealed file", ErrReceiptConflict)
}
