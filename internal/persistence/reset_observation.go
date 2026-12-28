package persistence

import (
	"context"
	"encoding/json"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// ObserveUnconfirmedMount records target evidence only. This transaction
// cannot assign a handle, complete a task, publish an outcome or free a slot.
func (l ResetLedger) ObserveUnconfirmedMount(ctx context.Context, f contract.ReceiptFact, proof contract.ResetClearance) error {
	if l.parent == nil || f.Delivery != contract.DispatchUnknown || f.StartHandle != "" || proof.RunID != f.Call.RunID ||
		!proof.Proof.Valid() || !proof.CheckedAt.After(f.ObservedAt) || proof.CheckedAt.After(time.Now()) || !proof.ValidUntil.After(time.Now()) {
		return ErrResetPending
	}
	tx, err := l.beginExecutionWrite(ctx, f.Call.RunID)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = l.checkCall(ctx, tx, f.Call); err != nil {
		return err
	}
	if err = confirmReceiptIn(ctx, tx, f); err != nil {
		return err
	}
	body, err := json.Marshal(struct {
		Proof          contract.ResetClearance `json:"observation"`
		Operation      string                  `json:"operation_id"`
		ResetOperation string                  `json:"reset_operation_id"`
		Request        string                  `json:"request_id"`
	}{proof, f.Call.OperationID, l.parent.original.OperationID, f.Call.RequestID})
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'target_readiness_observed',$4,clock_timestamp(),$5::jsonb
 FROM run_events WHERE run_id=$1
 HAVING clock_timestamp()<LEAST($6::timestamptz,$7::timestamptz)
 AND count(*) FILTER(WHERE attempt_id=$3 AND kind='target_readiness_observed')=0
 AND EXISTS(SELECT 1 FROM runs r JOIN plans p USING(plan_id)
 WHERE r.run_id=$1 AND p.digest=$8 AND r.slot_released_at IS NULL)`,
		f.Call.RunID, f.Call.StepKey, f.Call.AttemptID, proof.CheckedAt, string(body), proof.ValidUntil, f.Call.Deadline, proof.PlanDigest)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrResetPending
	}
	return commitExecutionWrite(tx)
}
