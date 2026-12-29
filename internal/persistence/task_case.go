package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// TaskCase is a separate, bounded check after a released task. Its scope
// comes from the original plan, never from the late response.
type TaskCase struct {
	ExitObserved bool                   `json:"-"`
	StopRecorded bool                   `json:"-"`
	Confirmed    bool                   `json:"confirmed"`
	ID           string                 `json:"recovery_id"`
	Run          string                 `json:"run_id"`
	Plan         string                 `json:"plan_id"`
	Operation    string                 `json:"operation_id"`
	Target       planner.TargetIdentity `json:"target"`
	Deadline     time.Time              `json:"deadline"`
}

func isTaskObservation(f contract.ReceiptFact) bool {
	return f.Call.Executor.ID == "task-http" && f.Call.Provider.ID == "http-task" &&
		f.Call.Action == contract.ActionInspect && f.Snapshot != nil && f.Snapshot.ResolvedHandle == ""
}

// The caller holds the original Run lock. Only a fresh, case-bound read
// can close the case. Arrival order and a stop acknowledgement cannot.
func recordTaskCase(ctx context.Context, tx *sql.Tx, f contract.ReceiptFact) (*TaskCase, error) {
	c := f.Call
	if c.RecoveryID != "" {
		if f.Snapshot.Exited && f.Snapshot.Reclaimed && !f.Snapshot.CleanupPending {
			return nil, closeTaskCase(ctx, tx, f)
		}
		if f.Snapshot.RemoteStatus == "running" {
			return confirmOpenTaskCase(ctx, tx, f)
		}
		return nil, nil
	}
	if f.Snapshot.RemoteStatus != "running" {
		return nil, nil
	}
	var item TaskCase
	var target []byte
	var started time.Time
	// A response already observed before the release inspection even
	// started cannot contradict that release. Overlap needs a new read.
	err := tx.QueryRowContext(ctx, `SELECT r.plan_id,p.snapshot->'steps'->(s.ordinal-1)->'target',q.observed_at,
 EXISTS(SELECT FROM run_events issued WHERE issued.run_id=r.run_id AND issued.kind='execution_call_recorded'
 AND issued.internal_request_id=$6 AND issued.observed_at>r.slot_released_at AND issued.seq>r.outcome_event_seq
 AND issued.observed_at<=$7 AND issued.attempt_id=e.attempt_id)
 FROM runs r JOIN plans p USING(plan_id) JOIN step_runs s USING(run_id)
 JOIN run_events e ON e.run_id=r.run_id AND e.step_key=s.step_key
 JOIN run_events q ON q.run_id=e.run_id AND q.step_key=e.step_key AND q.attempt_id=e.attempt_id
 AND q.kind='execution_call_recorded' AND q.internal_request_id=e.internal_request_id AND q.payload->'call'=e.payload#>'{fact,call}'
 WHERE r.run_id=$1 AND s.step_key=$2 AND e.attempt_id=$3 AND r.finished_at IS NOT NULL AND r.slot_released_at IS NOT NULL
 AND q.payload#>>'{call,operation_id}'=$4 AND q.payload#>>'{call,handle}'=$5
 AND `+taskReleaseSQL+` ORDER BY q.observed_at DESC LIMIT 1`, c.RunID, c.StepKey, c.AttemptID, c.OperationID, c.Handle, c.RequestID, f.ObservedAt).Scan(&item.Plan, &target, &started, &item.Confirmed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if f.ObservedAt.Before(started) {
		return nil, nil
	}
	if json.Unmarshal(target, &item.Target) != nil || item.Target.Authority == "" || item.Target.ResourceID == "" || item.Target.Revision == "" {
		return nil, ErrReceiptConflict
	}
	// Deduplicate the observation independently of the transport result ID.
	key, err := auditDigest([]any{c.OperationID, c.BindingDigest, c.Handle, f.ObservedAt, f.Snapshot})
	if err != nil {
		return nil, err
	}
	item.Run, item.Operation, item.ID = c.RunID, c.OperationID, newRecordID()
	err = tx.QueryRowContext(ctx, `INSERT INTO run_recovery_cases(recovery_id,run_id,operation_id,fact_key,opened_at)
 SELECT $1,$2,$3,$4,statement_timestamp() WHERE NOT EXISTS (
 SELECT FROM run_recovery_cases WHERE run_id=$2 AND operation_id=$3 AND closed_at IS NULL)
 ON CONFLICT (run_id,operation_id,fact_key) DO NOTHING RETURNING opened_at+interval '10 seconds'`,
		item.ID, item.Run, item.Operation, key).Scan(&item.Deadline)
	if errors.Is(err, sql.ErrNoRows) {
		if item.Confirmed {
			return confirmOpenTaskCase(ctx, tx, f)
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item.Deadline = item.Deadline.UTC()
	if err := appendExecutionEvent(ctx, tx, c, "task_recovery_opened", f.ResultID, f.ObservedAt, item); err != nil {
		return nil, err
	}
	return &item, nil
}

// The original Run's exit predates this incident. Only an exit recorded
// inside this incident turns its subsequent checks into read-only work.
const taskCaseExitSQL = `SELECT FROM run_events e WHERE e.run_id=k.run_id
 AND e.payload#>>'{fact,call,operation_id}'=k.operation_id
 AND e.payload#>>'{fact,call,recovery_id}'=k.recovery_id AND ` + taskExitSQL

// A running observation must belong to a fresh inspection of this
// incident. Its arrival order cannot prove that the task is still active.
const taskCaseRunningSQL = `SELECT FROM run_events q JOIN run_events f
 ON f.run_id=q.run_id AND f.attempt_id=q.attempt_id AND f.step_key=q.step_key
 AND f.internal_request_id=q.internal_request_id AND f.seq>q.seq
 AND f.kind='execution_receipt_recorded' AND f.payload#>'{fact,call}'=q.payload->'call'
 WHERE q.run_id=k.run_id AND q.kind='execution_call_recorded'
 AND q.payload#>>'{call,operation_id}'=k.operation_id AND q.payload#>>'{call,recovery_id}'=k.recovery_id
 AND q.payload#>>'{call,action}'='inspect' AND q.observed_at>=k.opened_at AND f.observed_at>=q.observed_at
 AND f.payload#>>'{fact,delivery}'='dispatched' AND f.payload#>'{fact,error_code}' IS NULL
 AND f.payload#>>'{fact,snapshot,RemoteStatus}'='running'
 AND NOT EXISTS(` + taskCaseExitSQL + `)`

// Both an independent inspection and the recovery worker can supply the
// first fresh proof. The caller holds the Run lock. Never renew the budget
// or apply a receipt from a different case to a newer one.
func confirmOpenTaskCase(ctx context.Context, tx *sql.Tx, f contract.ReceiptFact) (*TaskCase, error) {
	c := f.Call
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT e.payload FROM run_recovery_cases k JOIN run_events e USING(run_id)
 WHERE k.run_id=$1 AND k.operation_id=$2 AND ($3='' OR k.recovery_id=$3) AND k.closed_at IS NULL
 AND e.kind='task_recovery_opened' AND e.payload->>'recovery_id'=k.recovery_id
 AND (($3='' AND NOT EXISTS(`+taskCaseExitSQL+`)) OR EXISTS(`+taskCaseRunningSQL+` AND q.internal_request_id=$4 AND f.result_id=$5))
 AND e.payload->>'confirmed'='false' AND NOT EXISTS(
 SELECT FROM run_events v WHERE v.run_id=k.run_id AND v.kind='task_recovery_confirmed'
 AND v.payload->>'recovery_id'=k.recovery_id)`, c.RunID, c.OperationID, c.RecoveryID, c.RequestID, f.ResultID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var item TaskCase
	if json.Unmarshal(raw, &item) != nil || item.Run != c.RunID || item.Operation != c.OperationID {
		return nil, ErrReceiptConflict
	}
	item.Confirmed = true
	if err := appendExecutionEvent(ctx, tx, c, "task_recovery_confirmed", f.ResultID, f.ObservedAt, map[string]string{"operation_id": c.OperationID, "recovery_id": item.ID}); err != nil {
		return nil, err
	}
	return &item, nil
}

func closeTaskCase(ctx context.Context, tx *sql.Tx, f contract.ReceiptFact) error {
	c := f.Call
	var id string
	err := tx.QueryRowContext(ctx, `UPDATE run_recovery_cases k SET closed_at=statement_timestamp()
 WHERE k.run_id=$1 AND k.operation_id=$2 AND k.recovery_id=$3 AND k.closed_at IS NULL
 AND EXISTS(SELECT FROM attempts a WHERE a.run_id=k.run_id AND a.operation_id=k.operation_id
 AND a.attempt_id=$4 `+validTaskStartSQL+`)
 AND EXISTS(SELECT FROM run_events q WHERE q.run_id=k.run_id AND q.kind='execution_call_recorded'
 AND q.internal_request_id=$5 AND q.payload#>>'{call,recovery_id}'=k.recovery_id AND q.observed_at>=k.opened_at
 AND q.observed_at<=$6 AND NOT EXISTS(SELECT FROM run_events e WHERE e.run_id=q.run_id AND e.attempt_id=q.attempt_id
 AND e.seq>q.seq AND e.kind='execution_receipt_recorded' AND e.payload#>>'{fact,snapshot,RemoteStatus}'='running'
 AND e.observed_at>=q.observed_at))
 RETURNING recovery_id`, c.RunID, c.OperationID, c.RecoveryID, c.AttemptID, c.RequestID, f.ObservedAt).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return appendExecutionEvent(ctx, tx, c, "task_recovery_closed", f.ResultID, f.ObservedAt, map[string]string{"recovery_id": id, "operation_id": c.OperationID})
}

// TaskCaseClosed requires the original case and its committed close event.
// Absence from an open-case scan alone cannot prove cleanup.
func (r Runs) TaskCaseClosed(ctx context.Context, v ReviewResult) (bool, error) {
	return taskCaseClosed(ctx, r.DB, v)
}

func taskCaseClosed(ctx context.Context, q queryRower, v ReviewResult) (bool, error) {
	var closed bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT FROM run_recovery_cases k JOIN run_events e USING(run_id)
 WHERE k.run_id=$1 AND k.operation_id=$2 AND k.recovery_id=$3 AND k.closed_at>=k.opened_at
 AND e.kind='task_recovery_closed' AND e.payload->>'recovery_id'=k.recovery_id
 AND e.payload->>'operation_id'=k.operation_id)`, v.Run, v.Operation, v.RecoveryID).Scan(&closed)
	return closed, err
}

// OpenTaskCases reads only outstanding cases. Reject incomplete scopes
// instead of silently admitting an operation against an unknown target.
func (r Runs) OpenTaskCases(ctx context.Context) ([]TaskCase, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT e.payload,
 EXISTS(SELECT FROM run_events q WHERE q.run_id=k.run_id AND q.kind='execution_call_recorded'
 AND q.payload#>>'{call,recovery_id}'=k.recovery_id AND q.payload#>>'{call,action}'='stop'),
 EXISTS(SELECT FROM run_events q WHERE q.run_id=k.run_id AND q.attempt_id=a.attempt_id
 AND q.kind='task_recovery_confirmed' AND q.payload->>'recovery_id'=k.recovery_id)
 OR EXISTS(`+taskCaseRunningSQL+`), EXISTS(`+taskCaseExitSQL+`)
 FROM run_recovery_cases k
 JOIN attempts a USING(run_id,operation_id) JOIN runs r USING(run_id)
 JOIN step_runs s USING(run_id,step_key) JOIN plans p ON p.plan_id=r.plan_id
 LEFT JOIN run_events e ON e.run_id=k.run_id AND e.attempt_id=a.attempt_id AND e.kind='task_recovery_opened'
 AND e.payload->>'recovery_id'=k.recovery_id AND e.payload->>'operation_id'=k.operation_id
 AND e.payload->>'run_id'=k.run_id AND e.payload->>'plan_id'=r.plan_id
 AND e.payload->'target'=p.snapshot->'steps'->(s.ordinal-1)->'target'
 AND (e.payload->>'deadline')::timestamptz=k.opened_at+interval '10 seconds'
 WHERE k.closed_at IS NULL ORDER BY k.opened_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []TaskCase
	for rows.Next() {
		var raw []byte
		var item TaskCase
		var confirmed bool
		if err := rows.Scan(&raw, &item.StopRecorded, &confirmed, &item.ExitObserved); err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &item) != nil || item.Target.Authority == "" || item.Target.ResourceID == "" || item.Target.Revision == "" {
			return nil, ErrReceiptConflict
		}
		item.Confirmed = item.Confirmed || confirmed
		result = append(result, item)
	}
	return result, rows.Err()
}

// Automatic control is confined to the original incident budget. After
// expiry only a committed manual review can authorize a bounded read.
// Guard each stored timestamp before casting so a damaged sibling review
// cannot abort validation of an independent budget.
const taskCaseControlSQL = `SELECT 1 FROM run_recovery_cases k
 WHERE k.run_id=a.run_id AND k.operation_id=a.operation_id AND k.closed_at IS NULL
 AND k.recovery_id=body->>'recovery_id' AND (body->>'deadline')::timestamptz>statement_timestamp() AND (
 (body->>'cleanup_deadline')::timestamptz=k.opened_at+interval '10 seconds'
 OR (body->>'action'='inspect' AND EXISTS(
 WITH wanted AS (SELECT DISTINCT run_id,reconcile_id FROM requests
   WHERE operation='reconcile' AND run_id=k.run_id AND operation_id=k.operation_id)
 SELECT 1 ` + reviewLedgerSQL + `
 WHERE req.operation_id=k.operation_id AND req.first_at>=k.opened_at AND latest.payload->>'state'='pending'
 AND history.recovery_id=k.recovery_id
 AND NOT EXISTS(SELECT FROM jsonb_array_elements_text(history.deadlines) d(value)
   WHERE CASE WHEN pg_input_is_valid(d.value,'timestamptz')
      THEN d.value::timestamptz IS DISTINCT FROM (body->>'cleanup_deadline')::timestamptz
      ELSE true END))))
 AND (body->>'action'<>'stop' OR EXISTS(` + taskCaseRunningSQL + `))`

func checkTaskCase(ctx context.Context, tx *sql.Tx, c contract.ExecutionCall) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	var valid bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM attempts a, (SELECT $3::jsonb AS body) data
 WHERE a.run_id=$1 AND a.operation_id=$2 AND EXISTS(`+taskCaseControlSQL+`))`, c.RunID, c.OperationID, string(raw)).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrReceiptConflict
	}
	return nil
}
