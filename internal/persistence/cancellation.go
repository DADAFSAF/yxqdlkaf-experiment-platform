package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Cancellation is the caller-supplied reason for stopping a Run.
type Cancellation struct {
	Reason string `json:"reason"`
}

// CancelResult identifies the original request and the first accepted stop intent.
type CancelResult struct {
	RunID            string `json:"run_id"`
	RequestID        string `json:"request_id"`
	StopIntentID     string `json:"stop_intent_id,omitempty"`
	Status           string `json:"status"`
	StopRequested    bool   `json:"stop_requested"`
	OpenRecoveryCase bool   `json:"open_recovery_case"`
}

// Terminal reports whether the Run has already reached its committed outcome.
func (r CancelResult) Terminal() bool {
	return terminalRunStatus(r.Status)
}

func terminalRunStatus(status string) bool {
	return status == "completed" || status == "failed" || status == "cancelled"
}

// ErrNoLiveStop means applying a new stop requires reconciliation of the original Run.
var ErrNoLiveStop = errors.New("original run requires reconciliation before accepting a new stop")

// FindCancellation resolves a repeated request by its original Run and key.
func (r Runs) FindCancellation(ctx context.Context, runID, key string, body Cancellation) (CancelResult, error) {
	digest, err := auditDigest(body)
	if err != nil {
		return CancelResult{}, err
	}
	return findCancellation(ctx, r.DB, runID, key, digest)
}

func findCancellation(ctx context.Context, db queryRower, runID, key, digest string) (CancelResult, error) {
	var result CancelResult
	var storedDigest string
	err := db.QueryRowContext(ctx, `
		SELECT r.run_id,q.request_id,q.request_digest,r.status,r.stop_requested,
			COALESCE((SELECT payload->>'request_id' FROM run_events WHERE run_id=r.run_id AND kind='run_stop_requested' ORDER BY seq LIMIT 1),''),
			EXISTS (SELECT 1 FROM run_recovery_cases WHERE run_id=r.run_id AND closed_at IS NULL)
		FROM requests q JOIN runs r ON r.run_id=q.run_id
		WHERE q.operation='cancel' AND q.run_id=$1 AND q.idem_key=$2`, runID, key).
		Scan(&result.RunID, &result.RequestID, &storedDigest, &result.Status, &result.StopRequested, &result.StopIntentID, &result.OpenRecoveryCase)
	if err != nil {
		return CancelResult{}, err
	}
	if storedDigest != digest {
		return CancelResult{}, ErrSubmissionConflict
	}
	return result, nil
}

// A failed wait closes only the original attempt. An independent step that
// has not started yet still counts as interruptible. Use the same boundary
// for deciding the Run cause and for accepting a subsequent user stop.
const interruptibleStepsSQL = `EXISTS (
 SELECT 1 FROM step_runs s WHERE s.run_id=$1 AND s.ended_at IS NULL AND NOT EXISTS (
  SELECT 1 FROM run_events e WHERE e.run_id=s.run_id AND e.step_key=s.step_key AND (
    (e.kind='execution_receipt_recorded' AND CASE WHEN e.payload #>> '{fact,call,executor,id}'='task-http'
      THEN ` + taskExitSQL + `
      ELSE ` + reclaimedSnapshotSQL + ` OR
        e.payload #> '{fact,snapshot,Exited}'='true'::jsonb AND e.payload #>> '{fact,snapshot,RemoteStatus}' IS NOT NULL
    END) OR
    (e.kind='execution_call_recorded' AND (e.payload #>> '{call,action}'='stop'
      OR (e.payload #>> '{call,action}'='inspect' AND e.payload #>> '{call,executor,id}'='task-http'))
      AND COALESCE(e.payload #>> '{call,wait_failure}','') <> '')
  )
 ))`

// Record the cause with the first cleanup call under the Run lock. An
// inspect-only task may never produce a stop. This does not prove release.
func recordWaitDecision(ctx context.Context, tx *sql.Tx, call contract.ExecutionCall) error {
	_, err := tx.ExecContext(ctx, `UPDATE runs SET outcome_reason=$2
 WHERE run_id=$1 AND outcome_reason IS NULL AND NOT stop_requested AND finished_at IS NULL
 AND NOT `+interruptibleStepsSQL, call.RunID, call.WaitFailure)
	return err
}

// RequestCancellation records the request and first stop together under the Run lock.
// allowStop requires the live Runtime to have already closed ordinary launch.
func (r Runs) RequestCancellation(ctx context.Context, runID, key, requestID string, body Cancellation, allowStop bool) (CancelResult, error) {
	digest, err := auditDigest(body)
	if err != nil {
		return CancelResult{}, err
	}
	tx, err := r.beginExecutionWrite(ctx, runID)
	if err != nil {
		return CancelResult{}, err
	}
	defer tx.Rollback()
	result, err := findCancellation(ctx, tx, runID, key, digest)
	if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	var status string
	var stopRequested, stoppable bool
	if err := tx.QueryRowContext(ctx, `
		SELECT status,stop_requested,outcome_reason IS NULL AND `+interruptibleStepsSQL+`
 FROM runs WHERE run_id=$1`, runID).Scan(&status, &stopRequested, &stoppable); err != nil {
		return CancelResult{}, err
	}
	result = CancelResult{Status: status}
	first := !result.Terminal() && !stopRequested && stoppable
	if first && !allowStop {
		return CancelResult{}, ErrNoLiveStop
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO requests(request_id,source,operation,idem_key,request_digest,run_id,accepted_at)
		VALUES ($1,'api','cancel',$2,$3,$4,statement_timestamp())`, requestID, key, digest, runID); err != nil {
		return CancelResult{}, err
	}
	event := "cancel_request_recorded"
	if first {
		event = "run_stop_requested"
		if _, err := tx.ExecContext(ctx, `UPDATE runs SET stop_requested=true,outcome_reason='run_cancelled' WHERE run_id=$1`, runID); err != nil {
			return CancelResult{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO run_events(run_id,seq,kind,occurred_at,observed_at,payload)
		SELECT $1,COALESCE(max(seq),0)+1,$2,statement_timestamp(),statement_timestamp(),
			jsonb_build_object('request_id',$3::text,'reason',$4::text)
		FROM run_events WHERE run_id=$1`, runID, event, requestID, body.Reason); err != nil {
		return CancelResult{}, fmt.Errorf("record original cancellation: %w", err)
	}
	result, err = findCancellation(ctx, tx, runID, key, digest)
	if err != nil {
		return CancelResult{}, err
	}
	if err := commitExecutionWrite(tx); err != nil {
		return CancelResult{}, err
	}
	return result, nil
}
