package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// RecordStepReady links a one-shot readiness transition to an immutable,
// already committed inspection. A retry must identify the same evidence.
func (r Runs) RecordStepReady(ctx context.Context, fact contract.ReceiptFact) error {
	fact = canonicalReceipt(fact)
	c := fact.Call
	if c.Action != contract.ActionInspect || fact.Delivery != contract.Dispatched || fact.ErrorCode != "" || fact.Snapshot == nil || fact.ObservedAt.IsZero() {
		return ErrReceiptConflict
	}
	digest, err := auditDigest(fact)
	if err != nil {
		return err
	}
	tx, err := r.beginExecutionWrite(ctx, c.RunID)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var seq int64
	var previous sql.NullInt64
	var eligible bool
	err = tx.QueryRowContext(ctx, `SELECT e.seq,
 (SELECT (payload->>'receipt_seq')::bigint FROM run_events
 WHERE run_id=s.run_id AND step_key=s.step_key AND kind='step_ready'),
 s.status='running' AND s.ready_at IS NULL AND s.ended_at IS NULL
 AND s.step_deadline_at>e.observed_at AND NOT r.stop_requested AND r.finished_at IS NULL
 FROM run_events e JOIN step_runs s USING(run_id,step_key) JOIN runs r USING(run_id)
 JOIN attempts a USING(run_id,step_key,attempt_id)
 WHERE e.run_id=$1 AND e.step_key=$2 AND e.attempt_id=$3 AND a.operation_id=$4
 AND e.kind='execution_receipt_recorded' AND e.internal_request_id=$5
 AND e.result_id=$6 AND e.payload->>'digest'=$7 AND (a.external_handle #>> '{}'=$8
 OR (a.operation_id=$8 AND `+observedOriginalTaskSQL+`))`+validTaskStartSQL,
		c.RunID, c.StepKey, c.AttemptID, c.OperationID, c.RequestID, fact.ResultID, digest, c.Handle).Scan(&seq, &previous, &eligible)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("no matching inspection: %w", ErrReceiptConflict)
	}
	if err != nil {
		return fmt.Errorf("verify readiness evidence: %w", err)
	}
	if previous.Valid {
		if previous.Int64 == seq {
			return nil
		}
		return ErrReceiptConflict
	}
	if !eligible {
		return fmt.Errorf("step no longer eligible: %w", ErrReceiptConflict)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE step_runs SET ready_at=$3 WHERE run_id=$1 AND step_key=$2`, c.RunID, c.StepKey, fact.ObservedAt); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'step_ready',$4,$4,
 jsonb_build_object('request_id',$5::text,'receipt_seq',$6::bigint)
 FROM run_events WHERE run_id=$1`, c.RunID, c.StepKey, c.AttemptID, fact.ObservedAt, c.RequestID, seq); err != nil {
		return fmt.Errorf("append readiness event: %w", err)
	}
	return commitExecutionWrite(tx)
}
