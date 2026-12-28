package persistence

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

var (
	// ErrCallAlreadyRecorded prevents a reissued local request from becoming another dispatch.
	ErrCallAlreadyRecorded = errors.New("execution call already recorded")
	// ErrReceiptConflict means another fact owns the same identity or handle.
	ErrReceiptConflict = errors.New("conflicting execution receipt")
	// ErrReceiptMissing means a lookup completed without the requested result.
	ErrReceiptMissing = errors.New("original execution receipt not found")
	// ErrExecutionWriteUnknown requires checking the original call or receipt in storage.
	ErrExecutionWriteUnknown = errors.New("execution record commit outcome unknown")
)

const (
	executionCallEvent     = "execution_call_recorded"
	executionReceiptEvent  = "execution_receipt_recorded"
	executionConflictEvent = "execution_receipt_conflict"
)

type callEvent struct {
	Digest string                 `json:"digest"`
	Call   contract.ExecutionCall `json:"call"`
}

// RecordCall stores the immutable audit identity before forwarding to Dispatcher.
// An existing request ID is never a new permission to dispatch.
func (r Runs) RecordCall(ctx context.Context, call contract.ExecutionCall) error {
	return r.recordCall(ctx, call, time.Time{}, nil)
}

// RecordOutageCall backfills a stop that entered the trusted local route while
// storage was unavailable. The original attempt and time are checked again.
func (r Runs) RecordOutageCall(ctx context.Context, call contract.ExecutionCall, attemptedAt time.Time) error {
	if call.Action != contract.ActionStop || attemptedAt.IsZero() || !attemptedAt.Before(call.Deadline) {
		return errors.New("invalid original outage stop time or action")
	}
	return r.recordCall(ctx, call, attemptedAt.UTC(), nil)
}

type resetGuard interface {
	checkCall(context.Context, queryRower, contract.ExecutionCall) error
}

func (r Runs) recordCall(ctx context.Context, call contract.ExecutionCall, attemptedAt time.Time, reset resetGuard) error {
	if err := validateCall(call); err != nil {
		return err
	}
	if contract.RetiredProvider(call.Tool.ID) || contract.RetiredProvider(call.Provider.ID) || contract.RetiredExecutor(call.Executor.ID) {
		return ErrReceiptConflict
	}
	call.Deadline = call.Deadline.UTC()
	digest, err := auditDigest(call)
	if err != nil {
		return err
	}
	tx, err := r.beginExecutionWrite(ctx, call.RunID)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	existing, err := findEventDigest(ctx, tx, call, executionCallEvent, "")
	if err == nil {
		if existing == digest {
			return ErrCallAlreadyRecorded
		}
		return ErrReceiptConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check original execution call: %w", err)
	}
	if reset != nil {
		if err := reset.checkCall(ctx, tx, call); err != nil {
			return err
		}
	} else if call.Action == contract.ActionStart {
		if err := checkOrdinaryStart(ctx, tx, call.RunID); err != nil {
			return err
		}
	}
	if _, err := validateBoundOperation(ctx, tx, call, reset != nil); err != nil {
		return err
	}
	if call.RecoveryID != "" {
		if err := checkTaskCase(ctx, tx, call); err != nil {
			return err
		}
	}
	// A second caller may have read the same pre-dispatch snapshot. Serialize
	// start and HTTP task stop independently under the Run lock, even when
	// the first request has no receipt. Inspections remain repeatable.
	// Outage backfill records an action already attempted, not a new send.
	if call.Action == contract.ActionStart || (attemptedAt.IsZero() && isHTTPTaskStop(call)) {
		var issued bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_events
    WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3 AND kind='execution_call_recorded'
    AND payload #>> '{call,action}'=$4 AND COALESCE(payload#>>'{call,recovery_id}','')=$5)`, call.RunID, call.StepKey, call.AttemptID, call.Action, call.RecoveryID).Scan(&issued); err != nil {
			return err
		}
		if issued {
			return ErrCallAlreadyRecorded
		}
	}
	now := time.Now().UTC()
	if !attemptedAt.IsZero() {
		now = attemptedAt
	}
	if !now.Before(call.Deadline) {
		return context.DeadlineExceeded
	}
	payload := callEvent{digest, call}
	if err := appendExecutionEvent(ctx, tx, call, executionCallEvent, "", now, payload); err != nil {
		return err
	}
	cleanup := call.Action == contract.ActionStop || call.Action == contract.ActionInspect && call.Executor.ID == "task-http"
	if cleanup && call.WaitFailure != "" && call.WaitFailure != "run_cancelled" {
		if err := recordWaitDecision(ctx, tx, call); err != nil {
			return err
		}
	}
	return commitExecutionWrite(tx)
}

// RecordReceipt records one normalized fact. Both a local timeout and the later
// Provider result can be stored for the same call using distinct result IDs.
func (r Runs) RecordReceipt(ctx context.Context, fact contract.ReceiptFact) error {
	if err := validateReceipt(fact); err != nil {
		return err
	}
	fact = canonicalReceipt(fact)
	call := fact.Call
	callDigest, err := auditDigest(call)
	if err != nil {
		return err
	}
	digest, err := auditDigest(fact)
	if err != nil {
		return err
	}
	var terminal bool
	tx, err := r.lockExecution(ctx, call.RunID, &terminal)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	savedCall, err := findEventDigest(ctx, tx, call, executionCallEvent, "")
	if err != nil {
		return fmt.Errorf("read registered call for receipt: %w", err)
	}
	if savedCall != callDigest {
		return ErrReceiptConflict
	}

	receiptDigest, err := findEventDigest(ctx, tx, call, executionReceiptEvent, fact.ResultID)
	switch {
	case err == nil && receiptDigest == digest:
		return confirmStoredReceipt(ctx, tx, fact, digest, callDigest)
	case err == nil:
		return saveReceiptConflict(ctx, tx, fact, digest, "result identity already recorded")
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("check duplicate receipt: %w", err)
	}

	originalHandle, err := validateBoundOperation(ctx, tx, call, true)
	if err != nil {
		return err
	}
	if changed, err := conflictingTaskExit(ctx, tx, fact); err != nil {
		return err
	} else if changed {
		return saveReceiptConflict(ctx, tx, fact, digest, "original task terminal status changed")
	}
	if s := fact.Snapshot; s != nil && s.ResolvedHandle != "" {
		if call.Action != contract.ActionInspect || call.Handle != "lookup:"+call.OperationID || fact.Delivery != contract.Dispatched || *s != (contract.OperationSnapshot{ResolvedHandle: s.ResolvedHandle}) {
			return ErrReceiptConflict
		}
		update, err := tx.ExecContext(ctx, `UPDATE attempts SET external_handle=to_jsonb($5::text)
 WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3 AND operation_id=$4 AND external_handle IS NULL
 AND binding->>'handle_scope'='http-task-lookup' AND $5::text ~ '^[A-Za-z0-9_-]{1,128}$'`, call.RunID, call.StepKey, call.AttemptID, call.OperationID, s.ResolvedHandle)
		if err != nil {
			return err
		}
		if n, err := update.RowsAffected(); err != nil || n != 1 {
			return ErrReceiptConflict
		}
	}
	if fact.StartHandle != "" {
		if originalHandle != "" && originalHandle != fact.StartHandle {
			return saveReceiptConflict(ctx, tx, fact, digest, "original start handle changed")
		}
		if originalHandle == "" {
			_, err = tx.ExecContext(ctx, `
				UPDATE attempts SET external_handle=to_jsonb($5::text)
				WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3 AND operation_id=$4`,
				call.RunID, call.StepKey, call.AttemptID, call.OperationID, fact.StartHandle)
			if err != nil {
				return fmt.Errorf("persist original start handle: %w", err)
			}
		}
	}
	payload := struct {
		Digest string               `json:"digest"`
		Fact   contract.ReceiptFact `json:"fact"`
	}{digest, fact}
	if err := appendExecutionEvent(ctx, tx, call, executionReceiptEvent, fact.ResultID, fact.ObservedAt, payload); err != nil {
		return err
	}
	if !terminal {
		if err := recordTaskEffect(ctx, tx, fact); err != nil {
			return err
		}
	} else if isTaskObservation(fact) {
		opened, err := recordTaskCase(ctx, tx, fact)
		if err != nil {
			return err
		}
		if opened != nil && r.HoldTarget != nil {
			done := r.HoldTarget(*opened)
			defer done()
		}
	}
	return commitExecutionWrite(tx)
}

// ConfirmReceipt checks the original fact after a failed or uncertain commit.
func (r Runs) ConfirmReceipt(ctx context.Context, fact contract.ReceiptFact) error {
	return confirmReceiptIn(ctx, r.DB, fact)
}

func confirmReceiptIn(ctx context.Context, db queryRower, fact contract.ReceiptFact) error {
	fact = canonicalReceipt(fact)
	digest, err := auditDigest(fact)
	if err != nil {
		return err
	}
	callDigest, err := auditDigest(fact.Call)
	if err != nil {
		return err
	}
	return confirmStoredReceipt(ctx, db, fact, digest, callDigest)
}

// A matching digest alone cannot prove that the stored fact and its earlier
// call still belong to this attempt. Read both events from one snapshot.
func confirmStoredReceipt(ctx context.Context, db queryRower, fact contract.ReceiptFact, digest, callDigest string) error {
	raw, err := json.Marshal(fact)
	if err != nil {
		return err
	}
	var matches bool
	err = db.QueryRowContext(ctx, `SELECT COALESCE(
      r.step_key=$4 AND r.attempt_id=$5 AND r.payload->>'digest'=$6
      AND r.payload->'fact'=$7::jsonb AND r.observed_at=$8
      AND c.step_key=r.step_key AND c.attempt_id=r.attempt_id AND c.seq<r.seq
      AND c.payload->>'digest'=$9 AND c.payload->'call'=r.payload#>'{fact,call}',false)
    FROM run_events r LEFT JOIN run_events c
      ON c.run_id=r.run_id AND c.internal_request_id=r.internal_request_id
      AND c.kind='execution_call_recorded' AND c.result_id IS NULL
    WHERE r.run_id=$1 AND r.internal_request_id=$2 AND r.result_id=$3
      AND r.kind='execution_receipt_recorded'`, fact.Call.RunID, fact.Call.RequestID, fact.ResultID,
		fact.Call.StepKey, fact.Call.AttemptID, digest, string(raw), fact.ObservedAt.Truncate(time.Microsecond), callDigest).Scan(&matches)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrReceiptMissing
	}
	if err != nil {
		return fmt.Errorf("confirm original receipt: %w", err)
	}
	if !matches {
		return ErrReceiptConflict
	}
	return nil
}

func (r Runs) beginExecutionWrite(ctx context.Context, runID string) (*sql.Tx, error) {
	return r.lockExecution(ctx, runID, new(bool))
}

func (r Runs) lockExecution(ctx context.Context, runID string, terminal *bool) (*sql.Tx, error) {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin execution record: %w", err)
	}
	if err := tx.QueryRowContext(ctx, "SELECT finished_at IS NOT NULL FROM runs WHERE run_id = $1 FOR UPDATE", runID).Scan(terminal); err != nil {
		return nil, errors.Join(fmt.Errorf("lock execution event stream: %w", err), tx.Rollback())
	}
	return tx, nil
}

// Only a pre-addressed task or proxy rule may be controlled before
// a launch receipt arrives. This is never a substitute for a creation fact.
const originalControlHandle = `COALESCE(external_handle #>> '{}', CASE
 WHEN binding->>'handle_scope'='http-task-lookup' AND provider_ref->>'id'='http-task' AND executor_ref->>'id'='task-http' AND external_idem_key=operation_id THEN 'lookup:'||operation_id
 WHEN binding->>'handle_scope'='http-task' AND provider_ref->>'id'='http-task' AND executor_ref->>'id'='task-http' AND external_idem_key=operation_id THEN external_idem_key
 WHEN binding->>'handle_scope'='proxy-rule' AND provider_ref->>'id'='toxiproxy'
 AND executor_ref->>'id'='proxy-http' THEN external_idem_key END,'')`

func validateOriginal(ctx context.Context, tx *sql.Tx, call contract.ExecutionCall) (string, error) {
	return validateBoundOperation(ctx, tx, call, false)
}

func validateBoundOperation(ctx context.Context, tx *sql.Tx, call contract.ExecutionCall, allowReset bool) (string, error) {
	var handle string
	var binding json.RawMessage
	err := tx.QueryRowContext(ctx, `
		SELECT CASE WHEN $10 THEN COALESCE(external_handle #>> '{}','') ELSE `+originalControlHandle+` END,binding FROM attempts
		WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3 AND operation_id=$4 AND binding_digest=$5 AND (operation_type='start' OR ($11 AND operation_type IN ('reset','check_mount')))
		AND provider_ref=jsonb_build_object('id',$6::text,'version',$7::text)
		AND executor_ref=jsonb_build_object('id',$8::text,'version',$9::text)`,
		call.RunID, call.StepKey, call.AttemptID, call.OperationID, call.BindingDigest,
		call.Provider.ID, call.Provider.Version, call.Executor.ID, call.Executor.Version, call.Action == contract.ActionStart, allowReset && call.Action != contract.ActionStop).Scan(&handle, &binding)
	if err != nil {
		return "", fmt.Errorf("check attempt belongs to original binding: %w", err)
	}
	if call.Tool != contract.ToolRef(binding) {
		return "", ErrReceiptConflict
	}
	if call.Action != contract.ActionStart && handle != call.Handle {
		return "", ErrReceiptConflict
	}
	return handle, nil
}

func findEventDigest(ctx context.Context, db queryRower, call contract.ExecutionCall, kind, resultID string) (string, error) {
	var digest string
	err := db.QueryRowContext(ctx, `
		SELECT payload->>'digest' FROM run_events
		WHERE run_id=$1 AND internal_request_id=$2 AND kind=$3
			AND result_id IS NOT DISTINCT FROM NULLIF($4,'')`,
		call.RunID, call.RequestID, kind, resultID).Scan(&digest)
	return digest, err
}

func appendExecutionEvent(ctx context.Context, tx *sql.Tx, call contract.ExecutionCall, kind, resultID string, observed time.Time, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode execution event: %w", err)
	}
	query := `
		INSERT INTO run_events (run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload,internal_request_id,result_id)
		SELECT $1,COALESCE(max(seq),0)+1,$2,$3,$4,statement_timestamp(),$5,$6::jsonb,$7,NULLIF($8,'')
		FROM run_events WHERE run_id=$1`
	if kind == executionConflictEvent {
		query += ` ON CONFLICT (run_id,internal_request_id,result_id,(payload->>'candidate_digest'))
			WHERE kind='execution_receipt_conflict' DO NOTHING`
	}
	_, err = tx.ExecContext(ctx, query, call.RunID, call.StepKey, call.AttemptID, kind, observed, string(body), call.RequestID, resultID)
	if err != nil {
		return fmt.Errorf("insert execution event: %w", err)
	}
	return nil
}

func saveReceiptConflict(ctx context.Context, tx *sql.Tx, fact contract.ReceiptFact, digest, reason string) error {
	payload := struct {
		CandidateDigest string `json:"candidate_digest"`
		Reason          string `json:"reason"`
	}{digest, reason}
	if err := appendExecutionEvent(ctx, tx, fact.Call, executionConflictEvent, fact.ResultID, fact.ObservedAt, payload); err != nil {
		return err
	}
	if err := commitExecutionWrite(tx); err != nil {
		return err
	}
	return ErrReceiptConflict
}

func commitExecutionWrite(tx *sql.Tx) error {
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit execution event: %w: %w", ErrExecutionWriteUnknown, err)
	}
	return nil
}

func validateCall(call contract.ExecutionCall) error {
	if call.RecoveryID != "" && (call.Action == contract.ActionStart || call.Executor.ID != "task-http" || call.Provider.ID != "http-task" || call.CleanupDeadline.IsZero() || call.WaitFailure != "") {
		return ErrReceiptConflict
	}
	if call.RequestID == "" || call.RunID == "" || call.StepKey == "" || call.AttemptID == "" || call.OperationID == "" ||
		!call.Provider.Valid() || !call.Executor.Valid() || call.BindingDigest == "" || call.Deadline.IsZero() {
		return errors.New("incomplete execution call identity")
	}
	if !call.CleanupDeadline.IsZero() && (call.Action == contract.ActionStart || call.Deadline.After(call.CleanupDeadline)) {
		return errors.New("control call exceeds original cleanup deadline")
	}
	if call.NormalStop && (call.Action != contract.ActionStop || call.WaitFailure != "") {
		return errors.New("invalid cooperative stop")
	}
	switch call.Action {
	case contract.ActionStart:
		if call.Handle == "" {
			return nil
		}
	case contract.ActionStop, contract.ActionInspect:
		if call.Handle != "" {
			return nil
		}
	}
	return errors.New("invalid original call action or handle")
}

func validateReceipt(fact contract.ReceiptFact) error {
	if err := validateCall(fact.Call); err != nil {
		return err
	}
	if fact.ResultID == "" || fact.ObservedAt.IsZero() {
		return errors.New("receipt requires result identity and observation time")
	}
	switch fact.Delivery {
	case contract.NotDispatched, contract.DispatchUnknown, contract.Dispatched:
	default:
		return errors.New("invalid receipt delivery fact")
	}
	if fact.StartHandle != "" && (fact.Call.Action != contract.ActionStart || fact.Delivery != contract.Dispatched) {
		return errors.New("only an acknowledged start can record an original handle")
	}
	if state := fact.Snapshot; state != nil &&
		(fact.Call.Action == contract.ActionStart || state.Reclaimed && !state.Exited || state.ExitCode != nil && !state.Exited ||
			state.CleanupPending && (!state.Exited || state.Reclaimed)) {
		return errors.New("invalid original operation snapshot")
	}
	return validateTaskObservation(fact)
}

func auditDigest(value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode execution identity: %w", err)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

func canonicalReceipt(fact contract.ReceiptFact) contract.ReceiptFact {
	fact.Call.Deadline, fact.ObservedAt = fact.Call.Deadline.UTC(), fact.ObservedAt.UTC()
	return fact
}
