package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// ResetLedger is scoped to the freshly committed reservation. It records
// a single independent start using the ordinary receipt transaction.
type ResetLedger struct {
	Runs
	digest   string
	original contract.OperationIntent
	parent   *ResetInspector
}

func (l ResetLedger) RecordCall(ctx context.Context, c contract.ExecutionCall) error {
	return l.Runs.recordCall(ctx, c, time.Time{}, &l)
}

// CheckPending checks that the same registered call is still outstanding
// after waiting for a slot or a connection. It grants no new launch.
func (l ResetLedger) CheckPending(ctx context.Context, c contract.ExecutionCall) error {
	if err := l.checkCall(ctx, l.DB, c); err != nil {
		return err
	}
	expected, err := dispatchPayload(c)
	if err != nil {
		return err
	}
	var outstanding bool
	err = l.DB.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM run_events e WHERE run_id=$1 AND attempt_id=$2 AND kind='execution_call_recorded'
 AND internal_request_id=$3 AND payload=$4::jsonb AND step_key=$5 AND result_id IS NULL
 AND NOT EXISTS (SELECT 1 FROM run_events receipt WHERE receipt.run_id=e.run_id
 AND receipt.attempt_id=e.attempt_id AND receipt.kind='execution_receipt_recorded'))`,
		c.RunID, c.AttemptID, c.RequestID, expected, c.StepKey).Scan(&outstanding)
	if err != nil {
		return err
	}
	if !outstanding {
		return ErrResetPending
	}
	return nil
}

func (l *ResetLedger) checkCall(ctx context.Context, tx queryRower, c contract.ExecutionCall) error {
	expected := (contract.StartCall{RequestID: c.RequestID, Intent: l.original}).ExecutionCall()
	c.Deadline = c.Deadline.UTC()
	expected.Deadline = expected.Deadline.UTC()
	if c != expected || c.Action != contract.ActionStart || l.digest == "" {
		return ErrReceiptConflict
	}
	if l.parent != nil {
		return l.checkMount(ctx, tx, c)
	}
	var ready bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM attempts a JOIN runs r USING(run_id)
 JOIN artifact_uses u USING(run_id,step_key,attempt_id) JOIN artifacts f USING(artifact_id)
 WHERE a.run_id=$1 AND a.attempt_id=$2 AND a.operation_type='reset' AND a.intent_digest=$3
 AND a.external_handle IS NULL AND a.status='intent_recorded' AND a.deadline_at=$4 AND a.deadline_at>clock_timestamp()
 AND r.status IN ('accepted','running') AND r.finished_at IS NULL AND r.slot_released_at IS NULL AND r.outcome_event_seq IS NULL
 AND NOT `+pendingCaseSQL+`
 AND u.released_at IS NULL AND u.input_slot='summary' AND f.availability='available'
 AND f.file_id=a.intent#>>'{inputs,0,ref,id}' AND f.version::text=a.intent#>>'{inputs,0,ref,version}')`,
		c.RunID, c.AttemptID, l.digest, c.Deadline).Scan(&ready)
	if err != nil {
		return err
	}
	if !ready {
		return ErrResetPending
	}
	return nil
}

// ResetLaunch reconstructs the intent from the original typed values. PostgreSQL
// jsonb field order must not change the binding or request digest.
func (r Runs) ResetLaunch(ctx context.Context, b ResetPreparation, plan planner.Snapshot) (contract.OperationIntent, ResetLedger, error) {
	var zero contract.OperationIntent
	var windows []byte
	var at time.Time
	var digest string
	err := r.DB.QueryRowContext(ctx, `SELECT a.intent_digest,e.occurred_at,e.payload->'windows'
 FROM attempts a JOIN run_events e USING(run_id,step_key,attempt_id) JOIN runs r USING(run_id)
 WHERE a.run_id=$1 AND a.attempt_id=$2 AND a.operation_id=$3 AND r.plan_id=$4 AND a.operation_type='reset'
 AND e.kind='reset_intent_recorded' AND a.external_handle IS NULL AND a.status='intent_recorded'
 AND a.intent_digest=e.payload->>'intent_digest' AND a.deadline_at>clock_timestamp()`,
		b.Source.RunID, b.AttemptID, b.OperationID, plan.ID).Scan(&digest, &at, &windows)
	if err != nil {
		return zero, ResetLedger{}, err
	}
	var check ResetWindows
	if json.Unmarshal(windows, &check) != nil || !check.Complete {
		return zero, ResetLedger{}, ErrReceiptConflict
	}
	op, err := b.intent(plan, check, at.UTC())
	if err != nil {
		return zero, ResetLedger{}, err
	}
	input := artifact.ProtectedInput{Slot: "summary", Ref: b.Summary.Ref, Body: b.Summary.Body}
	actual, body, err := encodeIntent(op, []artifact.ProtectedInput{input})
	if err != nil || actual != digest {
		return zero, ResetLedger{}, errors.Join(ErrReceiptConflict, err)
	}
	var exact bool
	err = r.DB.QueryRowContext(ctx, `SELECT intent=$2::jsonb AND binding=$3::jsonb AND binding_digest=$4
 FROM attempts WHERE attempt_id=$1`, op.AttemptID, string(body), string(op.Binding), op.BindingDigest).Scan(&exact)
	if err != nil || !exact {
		return zero, ResetLedger{}, errors.Join(ErrReceiptConflict, err)
	}
	return op, ResetLedger{Runs: r, digest: digest, original: op}, nil
}
