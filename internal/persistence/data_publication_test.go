package persistence

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestDataRestartPreservesPublicationIdentity(t *testing.T) {
	db := reviewRecoveryDB(t)
	ctx := t.Context()
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
 ALTER TABLE runs ADD COLUMN artifact_retention_ms bigint;
 ALTER TABLE artifact_uses ADD COLUMN artifact_id text;
 CREATE TABLE artifacts(artifact_id text, file_id text, version bigint, kind text, schema_version text, original_name text,
 body_key text, sha256 text, size_bytes bigint, published_at timestamptz, availability text, request_digest text,
 producer_run text, producer_step text, producer_attempt text, producer_output text, fact_id text, requested_file_id text,
 upload_project_id text, upload_key text, expires_at timestamptz, retained boolean default false, source_ref jsonb);
 CREATE UNIQUE INDEX data_identity ON artifacts(producer_attempt,producer_output,fact_id) WHERE producer_attempt IS NOT NULL;
 UPDATE runs SET plan_id='plan';
 INSERT INTO plans VALUES ('plan','{"steps":[{"id":"step","capability":{"id":"data.generate","version":"v1"},
 "binding":{"contract_digest":"binding"},"intent":{"rows":10,"key_field":"id"}}]}');
 UPDATE attempts SET external_handle='"local"',intent='{"intent":{"run_id":"run","step_key":"step","attempt_id":"attempt",
 "operation_id":"op","binding_digest":"binding","action":"start","payload":{"rows":10,"key_field":"id"}}}';
 INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,payload) VALUES
 ('run',1,'step','attempt','execution_receipt_recorded','{"fact":{"delivery":"dispatched","call":{"operation_id":"op",
 "action":"inspect","handle":"local"},"snapshot":{"Exited":true,"Reclaimed":true,"ExitCode":0}}}');`)
	r := Runs{DB: db}
	a := contract.RecoveryAttempt{RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "op", Handle: "local", BindingDigest: "binding"}
	if _, _, err := r.OriginalDataOutput(ctx, a, "dataset"); !errors.Is(err, artifact.ErrNotIndexed) {
		t.Fatal(err)
	}
	if payload, ok, err := r.DataExitPayload(ctx, a); err != nil || !ok || len(payload) == 0 {
		t.Fatalf("missing first collection: %t %v", ok, err)
	}
	store, err := artifact.OpenLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	publisher, err := artifact.NewPublisher(store, ArtifactIndex{DB: db})
	if err != nil {
		t.Fatal(err)
	}
	rows := 10
	original, err := publisher.Publish(ctx, artifact.PublicationSpec{
		Identity: artifact.PublicationIdentity{AttemptID: a.AttemptID, OutputSlot: "dataset"}, Kind: capability.ComparisonInputRef,
		OriginalName: "dataset.jsonl", ReportedRows: &rows,
	}, strings.NewReader("{\"id\":\"one\"}\n"), 1024)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxIdleConns(0)
	check := func(valid bool) {
		t.Helper()
		rec, reported, err := r.OriginalDataOutput(ctx, a, "dataset")
		if valid && (err != nil || rec.Ref != original.Ref || reported != rows) || !valid && !errors.Is(err, ErrReceiptConflict) {
			t.Errorf("valid=%t ref=%v reported=%d err=%v", valid, rec.Ref, reported, err)
		}
	}
	check(true)
	db.SetMaxIdleConns(1)
	for _, state := range []string{"missing", "corrupt", "cleanup_pending", "expired", "excluded_from_backup"} {
		exec("UPDATE artifacts SET availability='" + state + "'")
		check(state == "missing" || state == "corrupt")
	}
	exec("UPDATE artifacts SET availability='available'")
	if _, ok, err := r.DataExitPayload(ctx, a); ok || !errors.Is(err, ErrReceiptConflict) {
		t.Errorf("index committed between lookup and collection: %t %v", ok, err)
	}
	exec(`UPDATE attempts SET intent=jsonb_set(intent,'{intent,payload,rows}','11')`)
	check(false)
	exec(`UPDATE attempts SET intent=jsonb_set(intent,'{intent,payload,rows}','10');
 UPDATE artifacts SET producer_step='other'`)
	check(false)
	exec(`UPDATE artifacts SET producer_step='step'`)
	check(true)
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if _, _, err := r.OriginalDataOutput(expired, a, "dataset"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	exec(`DELETE FROM artifacts WHERE producer_attempt='attempt'`)
	if _, _, err := r.OriginalDataOutput(ctx, a, "dataset"); !errors.Is(err, artifact.ErrNotIndexed) {
		t.Fatal(err)
	}
	if payload, ok, err := r.DataExitPayload(ctx, a); !errors.Is(err, ErrReceiptConflict) || ok || len(payload) != 0 {
		t.Errorf("manifest without index must not authorize republication: %t %v", ok, err)
	}
}

func TestComparisonRestartChecksResolvedSlots(t *testing.T) {
	db := reviewRecoveryDB(t)
	ctx := t.Context()
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
 CREATE TABLE artifacts(producer_attempt text,producer_output text,fact_id text);
 UPDATE runs SET plan_id='plan';
 INSERT INTO plans VALUES ('plan','{"steps":[{"id":"step","capability":{"id":"data.compare","version":"v1"},
 "binding":{"contract_digest":"binding"},"intent":{"mapping":{"keys":[]}}}]}');
 UPDATE attempts SET external_handle='"local"',intent='{"intent":{"run_id":"run","step_key":"step","attempt_id":"attempt",
 "operation_id":"op","binding_digest":"binding","action":"start","payload":{"mapping":{"keys":[]},
 "left":{"id":"batch","version":"1"},"right":{"id":"batch","version":"2"}}},
 "inputs":[{"slot":"left","ref":{"id":"batch","version":"1"}},{"slot":"right","ref":{"id":"batch","version":"2"}}]}';
 INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,payload) VALUES
 ('run',1,'step','attempt','execution_receipt_recorded','{"fact":{"delivery":"dispatched","call":{"operation_id":"op",
 "action":"inspect","handle":"local"},"snapshot":{"Exited":true,"Reclaimed":true,"ExitCode":0}}}');`)
	r := Runs{DB: db}
	a := contract.RecoveryAttempt{RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "op", Handle: "local", BindingDigest: "binding"}
	if _, ok, err := r.DataExitPayload(ctx, a); err != nil || !ok {
		t.Fatalf("valid comparison: %v %t", err, ok)
	}
	exec(`UPDATE attempts SET intent=jsonb_set(intent,'{intent,payload,left,version}','"2"')`)
	if _, ok, err := r.DataExitPayload(ctx, a); ok || !errors.Is(err, ErrReceiptConflict) {
		t.Fatalf("changed comparison input: %v %t", err, ok)
	}
	exec(`UPDATE attempts SET intent=jsonb_set(intent,'{intent,payload,left,version}','"1"');
 UPDATE run_events SET payload=jsonb_set(payload,'{fact,snapshot,ExitCode}','1')`)
	if _, ok, err := r.DataExitPayload(ctx, a); ok || err != nil {
		t.Fatalf("abnormal exit: %v %t", err, ok)
	}
}
