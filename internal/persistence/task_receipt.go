package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func isHTTPTaskStop(call contract.ExecutionCall) bool {
	return call.Action == contract.ActionStop && call.Provider.ID == "http-task" && call.Executor.ID == "task-http"
}

// Use the same attempt ledger as recovery, including late receipts. A
// registered start with a lost response still permits lookup by operation ID.
const validTaskStartSQL = ` AND (COALESCE(a.binding->>'handle_scope','') NOT IN ('http-task','http-task-lookup')
 OR (SELECT f.start_recorded AND NOT f.not_dispatched AND NOT f.identity_conflict
     FROM (` + attemptFactsSQL + `) f))`

// Check again at dispatch: an in-flight inspection can commit an exit after
// stop registration. Ambiguous older ledgers cannot authorize another stop.
const pendingTaskStop = ` AND NOT EXISTS (
 SELECT 1 FROM run_events e WHERE e.run_id=$1 AND e.step_key=$2 AND e.attempt_id=$3
 AND COALESCE(e.payload#>>'{call,recovery_id}',e.payload#>>'{fact,call,recovery_id}','')=COALESCE($9::jsonb#>>'{call,recovery_id}','')
 AND (` + taskExitSQL + ` OR (e.kind='execution_call_recorded'
 AND e.payload #>> '{call,action}'='stop' AND e.internal_request_id IS DISTINCT FROM $8))
)`

// HTTP task stops acknowledge delivery only. Lookup can resolve an original
// handle, but only a subsequent inspection of that job can prove exit.
func validateTaskObservation(f contract.ReceiptFact) error {
	s := f.Snapshot
	if f.Call.Provider.ID != "http-task" || f.Call.Executor.ID != "task-http" || s == nil {
		return nil
	}
	if f.Call.Action != contract.ActionInspect || f.Delivery != contract.Dispatched || f.ErrorCode != "" {
		return errors.New("task observation requires a successful inspect")
	}
	if f.Call.Handle == "lookup:"+f.Call.OperationID {
		if s.ResolvedHandle == "" || *s != (contract.OperationSnapshot{ResolvedHandle: s.ResolvedHandle}) {
			return errors.New("task lookup can only resolve the original handle")
		}
		return nil
	}
	switch s.RemoteStatus {
	case "running":
		if !s.Exited && s.ResolvedHandle == "" {
			return nil
		}
	case "succeeded", "failed", "cancelled":
		if s.Exited && s.ResolvedHandle == "" && s.Reclaimed != s.CleanupPending {
			return nil
		}
	}
	return errors.New("inconsistent HTTP task state and cleanup evidence")
}

// The first proof of a lost start can arrive during cleanup or manual
// reconciliation, when the normal running/ready callbacks no longer run.
// Persist the evidence time with the receipt. Only Runtime can advance the
// step, open a readiness gate or lift an existing review.
func recordTaskEffect(ctx context.Context, tx *sql.Tx, f contract.ReceiptFact) error {
	c := f.Call
	if c.Provider.ID != "http-task" || c.Executor.ID != "task-http" || c.RecoveryID != "" ||
		f.Delivery != contract.Dispatched || f.ErrorCode != "" || (f.StartHandle == "" && f.Snapshot == nil) {
		return nil
	}
	_, err := tx.ExecContext(ctx, `WITH first_effect AS (
  UPDATE step_runs s SET effective_at=$5
  FROM attempts a
  WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND a.operation_id=$4
   AND a.operation_type='start' AND a.binding->>'handle_scope' IN ('http-task','http-task-lookup')
   AND s.run_id=a.run_id AND s.step_key=a.step_key AND s.ended_at IS NULL AND s.effective_at IS NULL
   `+validTaskStartSQL+`
  RETURNING s.run_id
 )
 UPDATE runs SET started_at=$5 WHERE run_id=$1 AND started_at IS NULL AND finished_at IS NULL
 AND EXISTS (SELECT 1 FROM first_effect)`, c.RunID, c.StepKey, c.AttemptID, c.OperationID, f.ObservedAt)
	if err != nil {
		return fmt.Errorf("record first confirmed task effect: %w", err)
	}
	return nil
}

// The caller holds the Run lock. Cleanup may advance independently, but
// a second terminal outcome cannot supersede the first for this operation.
func conflictingTaskExit(ctx context.Context, tx queryRower, fact contract.ReceiptFact) (bool, error) {
	call, s := fact.Call, fact.Snapshot
	if call.Provider.ID != "http-task" || call.Executor.ID != "task-http" || s == nil || !s.Exited {
		return false, nil
	}
	var conflict bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM run_events e WHERE e.run_id=$1 AND e.step_key=$2 AND e.attempt_id=$3
 AND COALESCE(e.payload#>>'{fact,call,recovery_id}','')=$5
 AND `+taskExitSQL+` AND e.payload#>>'{fact,snapshot,RemoteStatus}'<>$4)`,
		call.RunID, call.StepKey, call.AttemptID, s.RemoteStatus, call.RecoveryID).Scan(&conflict)
	if err != nil {
		return false, fmt.Errorf("verify original task outcome: %w", err)
	}
	return conflict, nil
}

// A pre-addressed task can prove its identity without a start response.
// Require an actual observation. The operation key alone proves nothing.
const observedOriginalTaskSQL = `(a.external_handle IS NULL
 AND a.binding->>'handle_scope'='http-task' AND a.provider_ref->>'id'='http-task'
 AND a.executor_ref->>'id'='task-http' AND a.external_idem_key=a.operation_id
 AND e.kind='execution_receipt_recorded' AND e.payload#>>'{fact,call,action}'='inspect'
 AND e.payload#>>'{fact,call,operation_id}'=a.operation_id
 AND e.payload#>>'{fact,call,handle}'=a.operation_id
 AND e.payload#>>'{fact,delivery}'='dispatched' AND e.payload#>'{fact,error_code}' IS NULL
 AND e.payload#>>'{fact,snapshot,RemoteStatus}' IN ('running','succeeded','failed','cancelled'))`

// Keep persisted reads consistent with validateTaskObservation. JSON containment
// distinguishes boolean true from a string. A confirmed exit suppresses another
// stop even when there is no trustworthy release observation yet.
const taskExitSQL = `(e.kind='execution_receipt_recorded'
 AND e.payload #>> '{fact,call,action}'='inspect'
 AND e.payload #>> '{fact,call,handle}' <> 'lookup:' || (e.payload #>> '{fact,call,operation_id}')
 AND e.payload #>> '{fact,delivery}'='dispatched' AND e.payload #> '{fact,error_code}' IS NULL
 AND e.payload #> '{fact,snapshot,resolved_handle}' IS NULL
 AND e.payload #>> '{fact,snapshot,RemoteStatus}' IN ('succeeded','failed','cancelled')
 AND e.payload #> '{fact,snapshot,Exited}'='true'::jsonb)`

const reclaimedSnapshotSQL = `(e.payload #> '{fact,snapshot}' @> '{"Exited":true,"Reclaimed":true,"CleanupPending":false}'::jsonb)`
const taskReleaseSQL = `(` + taskExitSQL + ` AND ` + reclaimedSnapshotSQL + `)`
