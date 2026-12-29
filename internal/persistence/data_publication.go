package persistence

import (
	"context"
	"database/sql"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Both recovery paths must find the same frozen call. Comparison fills in
// its two resolved refs at dispatch; only those fields may differ.
const originalDataAttemptSQL = `
 FROM attempts a JOIN runs r USING(run_id) JOIN plans p ON p.plan_id=r.plan_id
 WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND a.operation_id=$4
 AND a.external_handle#>>'{}'=$5 AND a.binding_digest=$6 AND a.operation_type='start'
 AND a.intent->'intent' @> jsonb_build_object('run_id',a.run_id,'step_key',a.step_key,'attempt_id',a.attempt_id,
     'operation_id',a.operation_id,'action','start','binding_digest',a.binding_digest)
 AND EXISTS (SELECT 1 FROM jsonb_array_elements(p.snapshot->'steps') s
   WHERE s->>'id'=a.step_key AND s#>>'{binding,contract_digest}'=a.binding_digest
   AND CASE WHEN s#>>'{capability,id}'='data.compare' THEN
     s->'intent'=(a.intent#>'{intent,payload}')-'left'-'right'
     AND a.intent->'inputs' @> jsonb_build_array(
       jsonb_build_object('slot','left','ref',a.intent#>'{intent,payload,left}'),
       jsonb_build_object('slot','right','ref',a.intent#>'{intent,payload,right}'))
   ELSE s->'intent'=a.intent#>'{intent,payload}' END)`

// OriginalDataOutput only accepts the original inspected, successful process.
// The manifest count is independent of the number of rows in the file.
func (r Runs) OriginalDataOutput(ctx context.Context, a contract.RecoveryAttempt, slot string) (artifact.Record, int, error) {
	rec, err := (ArtifactIndex{DB: r.DB}).Lookup(ctx, artifact.PublicationIdentity{AttemptID: a.AttemptID, OutputSlot: slot})
	if err != nil {
		return artifact.Record{}, 0, err
	}
	var reported sql.NullInt64
	err = r.DB.QueryRowContext(ctx, `SELECT (SELECT (e.payload->>'reported_rows')::int FROM run_events e
 WHERE e.run_id=a.run_id AND e.step_key=a.step_key AND e.attempt_id=a.attempt_id AND e.kind='generation_manifest'
 AND e.payload->>'file_id'=$7 AND e.payload->>'request_digest'=$8)`+originalDataAttemptSQL+`
 AND EXISTS (SELECT 1 FROM artifacts f WHERE f.producer_run=a.run_id AND f.producer_step=a.step_key
   AND f.producer_attempt=a.attempt_id AND f.producer_output=$9 AND f.fact_id=''
   AND f.file_id=$7 AND f.version=$10 AND f.request_digest=$8 AND f.availability IN ('available','missing','corrupt'))
 AND `+inspectedLoadExitSQL,
		a.RunID, a.StepKey, a.AttemptID, a.OperationID, a.Handle, a.BindingDigest,
		rec.Ref.ID, rec.RequestDigest, slot, rec.Ref.Version).Scan(&reported)
	if errors.Is(err, sql.ErrNoRows) {
		return artifact.Record{}, 0, ErrReceiptConflict
	}
	if err != nil {
		return artifact.Record{}, 0, err
	}
	if slot == "dataset" && (!reported.Valid || !artifact.VerifyReportedRows(rec, int(reported.Int64))) {
		return artifact.Record{}, 0, ErrReceiptConflict
	}
	return rec, int(reported.Int64), nil
}

// DataExitPayload returns the resolved input references of the original start.
// A recovery stop, failed process or different binding cannot authorize collection.
func (r Runs) DataExitPayload(ctx context.Context, a contract.RecoveryAttempt) ([]byte, bool, error) {
	var payload []byte
	var normal, published bool
	// A manifest is committed with the index. If only one survives, never
	// allocate a replacement file from whatever remains in the workspace.
	err := r.DB.QueryRowContext(ctx, `SELECT a.intent#>'{intent,payload}',`+inspectedLoadExitSQL+`,
 EXISTS (SELECT 1 FROM run_events e WHERE e.run_id=a.run_id AND e.step_key=a.step_key
   AND e.attempt_id=a.attempt_id AND e.kind='generation_manifest')
 OR EXISTS (SELECT 1 FROM artifacts f WHERE f.producer_attempt=a.attempt_id
   AND f.producer_output IN ('dataset','result') AND f.fact_id='')`+originalDataAttemptSQL,
		a.RunID, a.StepKey, a.AttemptID, a.OperationID, a.Handle, a.BindingDigest).Scan(&payload, &normal, &published)
	if errors.Is(err, sql.ErrNoRows) || err == nil && published {
		return nil, false, ErrReceiptConflict
	}
	return payload, normal, err
}
