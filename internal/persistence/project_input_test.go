package persistence

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func projectInputIndex(t *testing.T) (ArtifactIndex, contract.Ref, func(string)) {
	t.Helper()
	index, _, ref := datasetConsumers(t)
	change := func(query string) {
		t.Helper()
		if _, err := index.DB.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	change(`ALTER TABLE runs ADD COLUMN artifact_retention_ms bigint;
 ALTER TABLE artifacts ADD COLUMN original_name text DEFAULT '', ADD COLUMN requested_file_id text,
 ADD COLUMN request_digest text DEFAULT 'digest', ADD COLUMN published_at timestamptz DEFAULT now(),
 ADD COLUMN expires_at timestamptz, ADD COLUMN retained boolean DEFAULT false, ADD COLUMN fact_id text DEFAULT '', ADD COLUMN source_ref jsonb;
 INSERT INTO plans(plan_id,project_id) VALUES('source','shop');
 INSERT INTO runs(run_id,plan_id) VALUES('old','source');
 UPDATE artifacts SET producer_run='old'`)
	return index, ref, change
}

func TestProjectInputOwnership(t *testing.T) {
	for _, origin := range []string{"upload", "previous-run"} {
		t.Run(origin, func(t *testing.T) {
			index, ref, change := projectInputIndex(t)
			ctx, db := t.Context(), index.DB
			run := Runs{DB: db}
			if origin == "upload" {
				change(`UPDATE artifacts SET upload_key='key', upload_project_id='shop', producer_run=NULL, producer_step=NULL,
 producer_attempt=NULL, producer_output=NULL, expires_at=now()+interval '1 day'`)
			}
			op := contract.OperationIntent{RunID: "run", StepKey: "load", AttemptID: "try", OperationID: "start", Action: contract.ActionStart, AttemptNo: 1,
				Provider: contract.Ref{ID: "k6", Version: "v1"}, Executor: contract.Ref{ID: "native", Version: "v1"},
				Binding: []byte("{}"), Payload: []byte("{}"), RecordedAt: time.Now(), Deadline: time.Now().Add(time.Minute)}
			inputs := []artifact.ProtectedInput{{Slot: "sample", Ref: ref, Body: artifact.Body{Key: "body", Integrity: artifact.Integrity{SHA256: "checksum", SizeBytes: 18}}}}
			use := artifact.BoundUse{RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, OperationID: op.OperationID, Slot: "sample", Ref: ref}
			const foreign = "UPDATE plans SET project_id='other' WHERE plan_id='plan'"
			const local = "UPDATE plans SET project_id='shop' WHERE plan_id='plan'"
			change(foreign)
			if err := run.StoreIntent(ctx, op, inputs); !errors.Is(err, artifact.ErrUnavailable) {
				t.Fatalf("foreign input at intent write: %v", err)
			}
			var clean bool
			if err := db.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT FROM attempts WHERE attempt_id='try')
 AND NOT EXISTS(SELECT FROM artifact_uses) AND NOT EXISTS(SELECT FROM run_events)`).Scan(&clean); err != nil || !clean {
				t.Fatalf("rollback=%v: %v", clean, err)
			}
			change(local)
			if err := run.StoreIntent(ctx, op, inputs); err != nil {
				t.Fatal(err)
			}
			check := func(allowed bool) {
				t.Helper()
				err := run.ConfirmIntent(ctx, op, inputs)
				if (err == nil) != allowed {
					t.Fatalf("confirm allowed=%v: %v", allowed, err)
				}
				rec, err := index.FindBoundUse(ctx, use)
				if allowed && (err != nil || rec.Ref != ref) || !allowed && !errors.Is(err, artifact.ErrUnavailable) {
					t.Fatalf("read allowed=%v: %v", allowed, err)
				}
			}
			check(true)
			// Simulate a mismatched restored index without changing any file bytes.
			change(foreign)
			db.SetMaxIdleConns(0)
			check(false)
			change(local)
			stopped, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := index.FindBoundUse(stopped, use); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
			defer stop()
			if err := run.ConfirmIntent(expired, op, inputs); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			check(true)
		})
	}
}

func TestProjectCopyReportIsolation(t *testing.T) {
	index, _, change := projectInputIndex(t)
	reports := Evaluations{DB: index.DB}
	reader := RunEvidenceReader{Artifacts: index}
	change(`ALTER TABLE evaluations ADD COLUMN state text DEFAULT 'completed', ADD COLUMN evidence_refs jsonb,
 ADD COLUMN rule_version text, ADD COLUMN failure_code text;
 CREATE TABLE reports(run_id text, report_id text, evaluation_id text, version text, created_at timestamptz DEFAULT now(), body jsonb);
 CREATE TABLE evidence(run_id text, evidence_id text, step_key text, attempt_id text, artifact_id text, source_ref jsonb,
 operation_id text, observed_at timestamptz DEFAULT now(), gap_reason text);
 INSERT INTO evidence(run_id,evidence_id,step_key,attempt_id,artifact_id,source_ref)
 VALUES ('old','proof-a','source','producer','a','{"output":"dataset"}');
 INSERT INTO evaluations(run_id,initial,evaluation_id,evidence_refs) VALUES ('old',true,'eval-a','["proof-a"]');
 INSERT INTO reports(run_id,report_id,evaluation_id,version,body) VALUES
 ('old','report-a','eval-a','v1','{"dimensions":[],"evidence":[{"evidence_id":"proof-a","step_key":"source","file":{"id":"data","version":"7"}}]}')`)
	original, err := reports.FindReport(t.Context(), "old", "v1")
	if err != nil {
		t.Fatal(err)
	}
	change(`UPDATE plans SET project_id='second' WHERE plan_id='plan';
 INSERT INTO artifacts(artifact_id,file_id,version,producer_run,producer_step,producer_attempt,producer_output,kind,schema_version,availability,body_key,sha256,size_bytes)
 VALUES ('b','copy',7,'run','source','copy-attempt','dataset','comparison-jsonl','v1','available','other-body','checksum',18);
 INSERT INTO evidence(run_id,evidence_id,step_key,attempt_id,artifact_id,source_ref)
 VALUES ('run','proof-b','source','copy-attempt','b','{"output":"dataset"}');
 INSERT INTO evaluations(run_id,initial,evaluation_id,evidence_refs) VALUES ('run',true,'eval-b','["proof-b"]');
 INSERT INTO reports(run_id,report_id,evaluation_id,version,body) VALUES
 ('run','report-b','eval-b','v1','{"dimensions":[],"evidence":[{"evidence_id":"proof-b","step_key":"source","file":{"id":"copy","version":"7"}}]}')`)
	index.DB.SetMaxIdleConns(0)
	for _, test := range []struct{ run, report, file, proof, foreign string }{
		{"old", "report-a", "data", "proof-a", "proof-b"},
		{"run", "report-b", "copy", "proof-b", "proof-a"},
	} {
		t.Run(test.run, func(t *testing.T) {
			t.Parallel()
			current, err := reports.FindReport(t.Context(), test.run, "v1")
			if err != nil || current.ID != test.report || current.Version != "v1" {
				t.Fatalf("report %s: %v", current.ID, err)
			}
			if test.run == original.RunID && !bytes.Equal(original.Body, current.Body) {
				t.Fatal("original report changed")
			}
			scope := contract.Ref{ID: current.ID, Version: current.Version}
			item, err := reader.FindEvidence(t.Context(), test.run, test.proof, &scope)
			if err != nil || item.Artifact == nil || item.Artifact.Ref != (contract.Ref{ID: test.file, Version: "7"}) {
				t.Fatalf("incorrect evidence for %s: %v", test.run, err)
			}
			if _, err := reader.FindEvidence(t.Context(), test.run, test.foreign, &scope); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("foreign evidence: %v", err)
			}
		})
	}
}
