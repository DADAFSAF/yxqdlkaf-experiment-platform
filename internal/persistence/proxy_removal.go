package persistence

import (
	"context"
	"encoding/json"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// ProxyEvent is one ordered fact from the original attempt, never a wall-clock comparison.
type ProxyEvent struct {
	Call *contract.ExecutionCall `json:"call,omitempty"`
	Fact *contract.ReceiptFact   `json:"fact,omitempty"`
}

// RecordProxyRemoval serializes the Runtime decision with new observations
// and retains both evidence identities in the same Run event stream.
func (r Runs) RecordProxyRemoval(ctx context.Context, check contract.ExecutionCall, decide func([]ProxyEvent) (string, error)) error {
	if check.Action != contract.ActionInspect || check.Handle == "" || decide == nil {
		return ErrReceiptConflict
	}
	tx, err := r.beginExecutionWrite(ctx, check.RunID)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := validateOriginal(ctx, tx, check); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT kind,payload FROM run_events
 WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3
 AND kind IN ('execution_call_recorded','execution_receipt_recorded','execution_receipt_conflict','proxy_removal_confirmed')
 ORDER BY seq`, check.RunID, check.StepKey, check.AttemptID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var events []ProxyEvent
	var confirmed bool
	for rows.Next() {
		var kind string
		var body []byte
		if err := rows.Scan(&kind, &body); err != nil {
			return err
		}
		if kind == executionConflictEvent {
			return ErrReceiptConflict
		}
		if kind == "proxy_removal_confirmed" {
			confirmed = true
			continue
		}
		var e ProxyEvent
		if err := json.Unmarshal(body, &e); err != nil {
			return err
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	creation, err := decide(events)
	if err != nil {
		return err
	}
	// A caller may have lost the previous commit acknowledgement. Require
	// a fresh absence check, then reuse the durable proof without duplicating it.
	if confirmed {
		return nil
	}
	now := time.Now().UTC()
	payload := map[string]any{"creation_evidence_request_id": creation, "absence_check": check, "confirmed_at": now}
	if err := appendExecutionEvent(ctx, tx, check, "proxy_removal_confirmed", "", now, payload); err != nil {
		return err
	}
	return commitExecutionWrite(tx)
}
