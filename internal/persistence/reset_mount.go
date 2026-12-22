package persistence

import (
	"context"
	"encoding/json"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// StoreMountCheck commits a new, independent probe only after confirming
// the original reset acceptance and its durable completion under the Run lock.
func (l ResetInspector) StoreMountCheck(ctx context.Context, plan planner.Snapshot, attempt, operation string) (contract.OperationIntent, ResetLedger, error) {
	var zero contract.OperationIntent
	c, p := l.original, plan.Execution.Reset
	if l.action != "reset" || p == nil || p.Route == nil || attempt == c.AttemptID || operation == c.OperationID {
		return zero, ResetLedger{}, ErrReceiptConflict
	}
	tx, err := l.beginExecutionWrite(ctx, c.RunID)
	if err != nil {
		return zero, ResetLedger{}, err
	}
	defer tx.Rollback()
	if err := l.accepted(ctx, tx); err != nil {
		return zero, ResetLedger{}, err
	}
	done, err := l.terminalFact(ctx, tx)
	if err != nil {
		return zero, ResetLedger{}, err
	}
	if done.Snapshot == nil || done.Snapshot.RemoteStatus != "ready" || done.ObservedAt.After(c.Deadline) {
		return zero, ResetLedger{}, ErrResetPending
	}
	var now time.Time
	var eligible bool
	err = tx.QueryRowContext(ctx, `SELECT clock_timestamp(),r.plan_id=$2 AND r.status IN ('accepted','running')
 AND r.outcome_event_seq IS NULL AND NOT `+pendingCaseSQL+`
 AND NOT EXISTS(SELECT 1 FROM attempts WHERE run_id=$1 AND operation_type='check_mount')
 AND EXISTS(SELECT 1 FROM artifact_uses WHERE run_id=$1 AND attempt_id=$3 AND input_slot='summary' AND released_at IS NULL)
 FROM runs r WHERE r.run_id=$1`, c.RunID, plan.ID, c.AttemptID).Scan(&now, &eligible)
	if err != nil {
		return zero, ResetLedger{}, err
	}
	deadline := done.ObservedAt.Add(time.Duration(p.CheckBudgetMS) * time.Millisecond)
	if !eligible || now.Before(done.ObservedAt.Truncate(time.Microsecond)) || !deadline.After(now) {
		return zero, ResetLedger{}, ErrResetPending
	}
	payload, err := json.Marshal(struct {
		Action        string `json:"action"`
		Machine       string `json:"machine_id"`
		ResetAttempt  string `json:"reset_attempt"`
		ResetHandle   string `json:"reset_handle"`
		ResultRequest string `json:"reset_result_request"`
	}{"check_mount", p.Request.Machine.ID, c.AttemptID, c.Handle, done.Call.RequestID})
	if err != nil {
		return zero, ResetLedger{}, err
	}
	op := contract.OperationIntent{RunID: c.RunID, StepKey: c.StepKey, AttemptID: attempt, AttemptNo: 1, OperationID: operation,
		Action: contract.ActionStart, Provider: c.Provider, Executor: c.Executor, Binding: c.Binding, BindingDigest: c.BindingDigest,
		Payload: payload, RecordedAt: now.UTC(), Deadline: deadline}
	digest, body, err := encodeIntent(op, nil)
	if err != nil {
		return zero, ResetLedger{}, err
	}
	if err := insertIntent(ctx, tx, op, digest, body, "check_mount"); err != nil {
		return zero, ResetLedger{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'check_mount_intent_recorded',$4,$4,
 jsonb_build_object('operation_id',$5::text,'intent_digest',$6::text,'reset_attempt',$7::text,'reset_result_request',$8::text)
 FROM run_events WHERE run_id=$1`, op.RunID, op.StepKey, attempt, op.RecordedAt, operation, digest, c.AttemptID, done.Call.RequestID)
	if err != nil {
		return zero, ResetLedger{}, err
	}
	if err := commitExecutionWrite(tx); err != nil {
		return zero, ResetLedger{}, err
	}
	return op, ResetLedger{Runs: l.Runs, original: op, digest: digest, parent: &l}, nil
}

func (l ResetLedger) checkMount(ctx context.Context, db queryRower, c contract.ExecutionCall) error {
	if err := l.parent.accepted(ctx, db); err != nil {
		return err
	}
	done, err := l.parent.terminalFact(ctx, db)
	if err != nil {
		return err
	}
	if done.Snapshot == nil || done.Snapshot.RemoteStatus != "ready" {
		return ErrResetPending
	}
	var ready bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM attempts a JOIN runs r USING(run_id) JOIN run_events e USING(run_id,step_key,attempt_id)
 WHERE a.run_id=$1 AND a.attempt_id=$2 AND a.operation_type='check_mount' AND a.intent_digest=$3
 AND a.deadline_at=$4 AND a.deadline_at>clock_timestamp() AND a.status='intent_recorded' AND a.external_handle IS NULL
 AND a.intent#>>'{intent,payload,reset_attempt}'=$5 AND a.intent#>>'{intent,payload,reset_result_request}'=$6
 AND e.kind='check_mount_intent_recorded' AND e.payload->>'intent_digest'=a.intent_digest
 AND e.payload->>'operation_id'=a.operation_id AND e.payload->>'reset_attempt'=$5 AND e.payload->>'reset_result_request'=$6
 AND r.status IN ('accepted','running') AND r.outcome_event_seq IS NULL AND NOT `+pendingCaseSQL+`)`,
		c.RunID, c.AttemptID, l.digest, c.Deadline, l.parent.original.AttemptID, done.Call.RequestID).Scan(&ready)
	if err != nil {
		return err
	}
	if !ready {
		return ErrResetPending
	}
	return nil
}
