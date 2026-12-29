package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func datasetConsumers(t *testing.T, names ...string) (ArtifactIndex, []artifact.BoundUse, contract.Ref) {
	t.Helper()
	db := reviewRecoveryDB(t)
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`ALTER TABLE artifact_uses ADD COLUMN artifact_id text, ADD COLUMN bound_at timestamptz;
 ALTER TABLE attempts ADD COLUMN request_spec jsonb, ADD COLUMN request_spec_digest text;
 ALTER TABLE plans ADD COLUMN project_id text;
 INSERT INTO plans(plan_id,project_id) VALUES ('plan','shop');
 UPDATE runs SET status='running', plan_id='plan';
 CREATE TABLE artifacts(artifact_id text, file_id text, version bigint, producer_run text,producer_step text,producer_attempt text,producer_output text,kind text,schema_version text,availability text,body_key text,sha256 text,size_bytes bigint);
 INSERT INTO artifacts VALUES ('a','data',7,'run','source','producer','dataset','comparison-jsonl','v1','available','body','checksum',18);
 ALTER TABLE artifacts ADD COLUMN upload_project_id text, ADD COLUMN upload_key text`)
	ref := contract.Ref{ID: "data", Version: "7"}
	basis, err := json.Marshal(map[string]any{"prerequisites": []StepBasis{{Step: "source", Condition: "output", Input: "dataset", Output: "dataset", AttemptID: "producer", File: &ref}}})
	if err != nil {
		t.Fatal(err)
	}
	inputs := []artifact.ProtectedInput{{Slot: "dataset", Ref: ref, Body: artifact.Body{Key: "body", Integrity: artifact.Integrity{SHA256: "checksum", SizeBytes: 18}}}}
	var uses []artifact.BoundUse
	runs := Runs{DB: db}
	for i, name := range names {
		exec("INSERT INTO run_events(run_id,seq,step_key,kind,payload) VALUES ('run',$1,$2,'step_schedulable',$3)", 2*i+1, name, string(basis))
		op := contract.OperationIntent{RunID: "run", StepKey: name, AttemptID: "try-" + name, AttemptNo: 1, OperationID: "op-" + name, Action: contract.ActionStart,
			Provider: contract.Ref{ID: "k6", Version: "v1"}, Executor: contract.Ref{ID: "native", Version: "v1"}, Binding: json.RawMessage(`{}`),
			Payload: json.RawMessage(`{"dataset_step":"source"}`), RecordedAt: time.Now(), Deadline: time.Now().Add(time.Minute)}

		if err := runs.StoreIntent(ctx, op, inputs); err != nil {
			t.Fatal(err)
		}
		if err := runs.ConfirmIntent(ctx, op, inputs); err != nil {
			t.Fatal(err)
		}
		uses = append(uses, artifact.BoundUse{RunID: op.RunID, StepKey: name, AttemptID: op.AttemptID, OperationID: op.OperationID, Slot: "dataset", Kind: capability.ComparisonInputRef})
	}
	return ArtifactIndex{DB: db}, uses, ref
}

func TestDatasetInputUsesCommittedProducer(t *testing.T) {
	index, uses, ref := datasetConsumers(t, "first")
	use := uses[0]
	ctx, db := t.Context(), index.DB
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	check := func(allowed bool) {
		t.Helper()
		got, err := index.DatasetInput(ctx, use, "source")
		if allowed && (err != nil || got != ref) || !allowed && !errors.Is(err, artifact.ErrUnavailable) {
			t.Fatalf("allowed=%t got=%v err=%v", allowed, got, err)
		}
	}
	check(true)
	use.OperationID = "other"
	check(false)
	use = uses[0]
	for _, pair := range [][2]string{
		{"producer_run='other'", "producer_run='run'"},
		{"producer_attempt='other'", "producer_attempt='producer'"},
		{"version=8", "version=7"},
		{"kind='load-dataset'", "kind='comparison-jsonl'"},
		{"sha256='modified'", "sha256='checksum'"},
	} {
		exec("UPDATE artifacts SET " + pair[0])
		check(false)
		exec("UPDATE artifacts SET " + pair[1])
		check(true)
	}
	db.SetMaxIdleConns(0)
	check(true)
	exec("UPDATE artifact_uses SET released_at=now()")
	check(false)
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := index.DatasetInput(stopped, use, "source"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDatasetConsumerIsolation(t *testing.T) {
	index, uses, ref := datasetConsumers(t, "first", "second")
	ctx := t.Context()
	check := func(label string, use artifact.BoundUse, allowed bool) {
		t.Helper()
		got, err := index.DatasetInput(ctx, use, "source")
		if allowed && (err != nil || got != ref) || !allowed && (!errors.Is(err, artifact.ErrUnavailable) || got.Valid()) {
			t.Errorf("%s: got %v, error %v", label, got, err)
		}
	}
	change := func(query string) {
		t.Helper()
		if _, err := index.DB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	var readers sync.WaitGroup
	for _, use := range uses {
		readers.Go(func() { check("shared input", use, true) })
	}
	readers.Wait()
	wrong := uses[0]
	wrong.Slot = "sample"
	check("wrong slot", wrong, false)
	wrong = uses[0]
	wrong.Kind.Version = "v2"
	check("wrong schema", wrong, false)
	change(`UPDATE attempts SET external_handle='"handle"' WHERE step_key='first'`)
	check("already started", uses[0], false)
	change("UPDATE attempts SET external_handle=NULL WHERE step_key='first'")
	change(`UPDATE attempts SET intent=jsonb_set(intent,'{intent,operation_id}','"op-second"') WHERE step_key='first'`)
	check("intent from sibling", uses[0], false)
	change(`UPDATE attempts SET intent=jsonb_set(intent,'{intent,operation_id}','"op-first"'), deadline_at=now()-interval '1 second' WHERE step_key='first'`)
	check("expired first attempt", uses[0], false)
	check("second still active", uses[1], true)
	change("UPDATE attempts SET deadline_at=now()+interval '1 minute' WHERE step_key='first'")
	check("before release", uses[0], true)
	change("UPDATE artifact_uses SET released_at=now() WHERE step_key='first'")
	index.DB.SetMaxIdleConns(0)
	check("first released", uses[0], false)
	check("second after reconnect", uses[1], true)
	change("UPDATE runs SET stop_requested=true")
	check("stop before staging", uses[1], false)
	change("UPDATE runs SET stop_requested=false, status='needs_review'")
	check("interrupted run", uses[1], false)
	change("UPDATE runs SET status='running', finished_at=now()")
	check("run closed", uses[1], false)
}
