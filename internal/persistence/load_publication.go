package persistence

import (
	"context"
	"database/sql"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Only a normal, reclaimed exit follows the summary publication path. A
// recovery stop must never manufacture that evidence.
const inspectedLoadExitSQL = `EXISTS (
 SELECT 1 FROM run_events e WHERE e.run_id=a.run_id AND e.step_key=a.step_key AND e.attempt_id=a.attempt_id
 AND e.kind='execution_receipt_recorded' AND e.payload#>>'{fact,delivery}'='dispatched'
 AND e.payload#>>'{fact,call,operation_id}'=a.operation_id AND e.payload#>>'{fact,call,action}'='inspect'
 AND e.payload#>'{fact,call,handle}'=a.external_handle
 AND e.payload#>'{fact,snapshot}' @> '{"Exited":true,"Reclaimed":true,"ExitCode":0}'::jsonb
)`

const summaryProofSQL = `jsonb_build_object('operation_id',a.operation_id,'file_id',f.file_id,
 'version',f.version::text,'sha256',f.sha256,'size_bytes',f.size_bytes,'request_digest',f.request_digest)`

const summaryProducerSQL = ` FROM attempts a JOIN artifacts f ON f.producer_run=a.run_id
 AND f.producer_step=a.step_key AND f.producer_attempt=a.attempt_id AND f.producer_output='summary'
 AND f.fact_id='' AND f.kind='load-summary' AND f.schema_version='v1' `

// RecordLoadPublication freezes the verified bytes before the workspace can
// disappear. Repeating an uncertain commit must match the original receipt.
func (r Runs) RecordLoadPublication(ctx context.Context, op contract.OperationIntent, output artifact.Record) error {
	tx, err := r.beginExecutionWrite(ctx, op.RunID)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var proof []byte
	err = tx.QueryRowContext(ctx, `SELECT `+summaryProofSQL+summaryProducerSQL+`
 JOIN step_runs s ON s.run_id=a.run_id AND s.step_key=a.step_key
 WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND a.operation_id=$4 AND a.binding_digest=$5
 AND s.ended_at IS NULL AND f.availability='available' AND f.file_id=$6 AND f.version=$7 AND f.body_key=$8
 AND f.sha256=$9 AND f.size_bytes=$10 AND f.request_digest=$11
 AND a.intent #> '{intent,payload}'=$12::jsonb AND `+inspectedLoadExitSQL+` FOR UPDATE OF f`,
		op.RunID, op.StepKey, op.AttemptID, op.OperationID, op.BindingDigest, output.Ref.ID, output.Ref.Version,
		output.Body.Key, output.Body.SHA256, output.Body.SizeBytes, output.RequestDigest, string(op.Payload)).Scan(&proof)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrReceiptConflict
	}
	if err != nil {
		return err
	}
	var matches bool
	err = tx.QueryRowContext(ctx, `SELECT payload=$4::jsonb FROM run_events WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3
 AND kind='load_summary_verified'`, op.RunID, op.StepKey, op.AttemptID, string(proof)).Scan(&matches)
	if err == nil {
		if !matches {
			return ErrReceiptConflict
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'load_summary_verified',statement_timestamp(),statement_timestamp(),$4::jsonb
 FROM run_events WHERE run_id=$1`, op.RunID, op.StepKey, op.AttemptID, string(proof))
	if err != nil {
		return err
	}
	return commitExecutionWrite(tx)
}

// OriginalLoadSummary resolves an existing output only. If the process ended
// normally, an absent publication remains pending for the original operation.
func (r Runs) OriginalLoadSummary(ctx context.Context, a contract.RecoveryAttempt) (artifact.Record, bool, error) {
	var required, sealed bool
	err := r.DB.QueryRowContext(ctx, `SELECT `+inspectedLoadExitSQL+`, EXISTS(
 SELECT 1 FROM run_events e WHERE e.run_id=a.run_id AND e.step_key=a.step_key AND e.attempt_id=a.attempt_id AND e.kind='load_summary_verified')
 FROM attempts a WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND a.operation_id=$4
 AND a.external_handle#>>'{}'=$5 AND a.binding_digest=$6
 AND a.operation_type='start' AND a.intent->'intent' @> jsonb_build_object(
   'run_id',a.run_id,'step_key',a.step_key,'attempt_id',a.attempt_id,
   'operation_id',a.operation_id,'action','start','binding_digest',a.binding_digest)
 AND EXISTS (SELECT 1 FROM runs r JOIN plans p USING(plan_id),jsonb_array_elements(p.snapshot->'steps') s
 WHERE r.run_id=a.run_id AND s->>'id'=a.step_key AND s->'intent'=a.intent#>'{intent,payload}'
 AND s#>>'{binding,contract_digest}'=a.binding_digest)`, a.RunID, a.StepKey, a.AttemptID, a.OperationID, a.Handle, a.BindingDigest).Scan(&required, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return artifact.Record{}, false, ErrReceiptConflict
	}
	if err != nil {
		return artifact.Record{}, false, err
	}
	if sealed && !required {
		return artifact.Record{}, false, ErrReceiptConflict
	}
	if !required {
		return artifact.Record{}, false, nil
	}
	rec, err := (ArtifactIndex{DB: r.DB}).Lookup(ctx, artifact.PublicationIdentity{AttemptID: a.AttemptID, OutputSlot: "summary"})
	// A verified publication must never be replaced by a fresh version.
	if sealed && errors.Is(err, artifact.ErrNotIndexed) {
		return artifact.Record{}, true, ErrReceiptConflict
	}
	if sealed && err == nil {
		completion := TrafficCompletion{RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID, Slot: "summary", Output: rec.Ref}
		if err := verifySummaryProof(ctx, r.DB, completion, true); err != nil {
			return artifact.Record{}, true, err
		}
	}
	return rec, true, err
}

func verifySummaryCompletion(ctx context.Context, tx *sql.Tx, c TrafficCompletion) error {
	return verifySummaryProof(ctx, tx, c, false)
}

// Only producer recovery may re-open a missing or damaged body. OpenPublished
// must verify its original bytes before publication or completion can proceed.
func verifySummaryProof(ctx context.Context, db queryRower, c TrafficCompletion, recheck bool) error {
	if c.Slot != "summary" || !c.Output.Valid() {
		return ErrReceiptConflict
	}
	var matches bool
	err := db.QueryRowContext(ctx, `SELECT count(*)=1 AND COALESCE(bool_and(e.payload=`+summaryProofSQL+`),false)`+summaryProducerSQL+`
 JOIN run_events e ON e.run_id=a.run_id AND e.step_key=a.step_key AND e.attempt_id=a.attempt_id
 WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND f.file_id=$4 AND f.version=$5 AND e.kind='load_summary_verified'
 AND (f.availability='available' OR ($6 AND f.availability IN ('missing','corrupt')))`,
		c.RunID, c.StepKey, c.AttemptID, c.Output.ID, c.Output.Version, recheck).Scan(&matches)
	if err != nil {
		return err
	}
	if !matches {
		return ErrReceiptConflict
	}
	return nil
}
