package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// ResetInspector allows only reads of a previously accepted reset. The
// caller must supply the exact private binding from the frozen plan.
type ResetInspector struct {
	Runs
	original contract.ControlCall
	action   string
}

func (r Runs) ResetInspector(original contract.ControlCall, action string) ResetInspector {
	return ResetInspector{Runs: r, original: original, action: action}
}

func (l ResetInspector) RecordCall(ctx context.Context, c contract.ExecutionCall) error {
	return l.Runs.recordCall(ctx, c, time.Time{}, l)
}

func (l ResetInspector) checkCall(ctx context.Context, db queryRower, c contract.ExecutionCall) error {
	if c != l.original.ExecutionCall() || c.Action != contract.ActionInspect || c.WaitFailure != "" || c.NormalStop {
		return ErrReceiptConflict
	}
	if err := l.accepted(ctx, db); err != nil {
		return err
	}
	fact, err := l.terminalFact(ctx, db)
	if err != nil {
		return err
	}
	if fact.Snapshot != nil {
		return ErrResetPending
	}
	return nil
}

// machineStartSQL binds the recorded intent to the accepted external task.
// Both live inspection and recovery use the same event order and handle.
const machineStartSQL = `intent.kind=a.operation_type||'_intent_recorded' AND intent.payload->>'intent_digest'=a.intent_digest
 AND intent.payload->>'operation_id'=a.operation_id
 AND issued.kind='execution_call_recorded' AND issued.payload#>>'{call,action}'='start'
 AND ack.kind='execution_receipt_recorded' AND ack.internal_request_id=issued.internal_request_id
 AND ack.payload#>'{fact,call}'=issued.payload->'call'
 AND ack.payload#>>'{fact,result_id}'=ack.result_id
 AND ack.payload#>>'{fact,call,request_id}'=issued.internal_request_id
 AND intent.seq<issued.seq AND issued.seq<ack.seq`

// accepted requires both the independent reservation and its exact accepted
// start. Neither the external handle column nor an unrelated ready result
// is sufficient. Read again under the Run lock before registering a query.
func (l ResetInspector) accepted(ctx context.Context, db queryRower) error {
	c := l.original
	if l.action != "reset" && l.action != "check_mount" {
		return ErrReceiptConflict
	}
	var body []byte
	var digest string
	var count int
	err := db.QueryRowContext(ctx, `SELECT count(*) OVER(),ack.payload->'fact',ack.payload->>'digest'
 FROM attempts a JOIN runs r USING(run_id) JOIN plans p USING(plan_id)
 JOIN run_events intent USING(run_id,step_key,attempt_id)
 JOIN run_events issued USING(run_id,step_key,attempt_id)
 JOIN run_events ack USING(run_id,step_key,attempt_id)
 WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND a.operation_id=$4
 AND a.operation_type=$9 AND a.external_handle=to_jsonb($5::text)
 AND a.binding=$6::jsonb AND a.binding=p.snapshot->'reset' AND a.binding_digest=$7
 AND a.intent#>>'{intent,payload,action}'=$9
 AND a.intent#>>'{intent,payload,machine_id}'=a.binding#>>'{request,machine,id}'
 AND a.deadline_at=$8 AND r.finished_at IS NULL AND r.slot_released_at IS NULL
 AND `+machineStartSQL+`
 AND ($9='reset' OR EXISTS(
 SELECT 1 FROM attempts parent JOIN run_events completed USING(run_id,step_key,attempt_id)
 WHERE parent.run_id=a.run_id AND parent.step_key=a.step_key AND parent.operation_type='reset'
 AND parent.attempt_id=a.intent#>>'{intent,payload,reset_attempt}' AND parent.external_handle=a.intent#>'{intent,payload,reset_handle}'
 AND parent.binding=a.binding AND completed.kind='execution_receipt_recorded' AND completed.seq<intent.seq
 AND completed.internal_request_id=a.intent#>>'{intent,payload,reset_result_request}'
 AND completed.payload#>>'{fact,snapshot,RemoteStatus}'='ready' AND completed.payload#>'{fact,call,handle}'=parent.external_handle))
 AND NOT EXISTS(SELECT 1 FROM attempts other WHERE other.run_id=a.run_id AND other.attempt_id<>a.attempt_id
 AND other.operation_type IN ('reset','check_mount') AND other.external_handle=a.external_handle)
 AND NOT EXISTS(SELECT 1 FROM run_events x WHERE x.run_id=a.run_id AND x.attempt_id=a.attempt_id AND x.kind='execution_receipt_conflict')`,
		c.RunID, c.StepKey, c.AttemptID, c.OperationID, c.Handle, string(c.Binding), c.BindingDigest, c.Deadline, l.action).Scan(&count, &body, &digest)
	if err != nil {
		return err
	}
	var fact contract.ReceiptFact
	if count != 1 || json.Unmarshal(body, &fact) != nil || fact.Delivery != contract.Dispatched || fact.StartHandle != c.Handle ||
		fact.Call.Action != contract.ActionStart || fact.ErrorCode != "" || !l.matches(fact, digest) {
		return ErrReceiptConflict
	}
	return nil
}

func (l ResetInspector) matches(f contract.ReceiptFact, digest string) bool {
	actual, err := auditDigest(f)
	a, c := f.Call, l.original
	return err == nil && actual == digest && a.RunID == c.RunID && a.StepKey == c.StepKey && a.AttemptID == c.AttemptID && a.OperationID == c.OperationID &&
		a.BindingDigest == c.BindingDigest && a.Provider == c.Provider && a.Executor == c.Executor
}

// Terminal reports only a durable result of an inspect on this acceptance.
// A missing terminal fact permits a bounded read, never a second start.
func (l ResetInspector) Terminal(ctx context.Context) (contract.ReceiptFact, error) {
	if err := l.accepted(ctx, l.DB); err != nil {
		return contract.ReceiptFact{}, err
	}
	return l.terminalFact(ctx, l.DB)
}

func (l ResetInspector) terminalFact(ctx context.Context, db queryRower) (contract.ReceiptFact, error) {
	var zero contract.ReceiptFact
	c := l.original
	var body []byte
	var digest string
	var count int
	err := db.QueryRowContext(ctx, `SELECT count(*) OVER(),ack.payload->'fact',ack.payload->>'digest'
 FROM run_events ack JOIN run_events q USING(run_id,step_key,attempt_id,internal_request_id)
 WHERE ack.run_id=$1 AND ack.attempt_id=$2 AND ack.kind='execution_receipt_recorded'
 AND q.kind='execution_call_recorded' AND q.seq<ack.seq AND q.payload->'call'=ack.payload#>'{fact,call}'
 AND q.internal_request_id=q.payload#>>'{call,request_id}' AND ack.result_id=ack.payload#>>'{fact,result_id}'
 AND ack.payload#>>'{fact,snapshot,RemoteStatus}' IN ('ready','failed','missing')`, c.RunID, c.AttemptID).Scan(&count, &body, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return zero, nil
	}
	if err != nil {
		return zero, err
	}
	var f contract.ReceiptFact
	if count != 1 || json.Unmarshal(body, &f) != nil || !l.matches(f, digest) || f.Call.Action != contract.ActionInspect ||
		f.Call.Handle != c.Handle || f.Delivery != contract.Dispatched || f.ErrorCode != "" || f.Snapshot == nil || f.Snapshot.Reclaimed {
		return zero, ErrReceiptConflict
	}
	if (l.action == "check_mount" && f.Snapshot.RemoteStatus == "ready") != (f.Snapshot.Mount != nil) {
		return zero, ErrReceiptConflict
	}
	return f, nil
}

// MountIssuedAt sets the lower bound for a fresh observation. The start
// was recorded after durable reset completion and before the probe POST.
func (l ResetInspector) MountIssuedAt(ctx context.Context) (time.Time, error) {
	return l.mountIssuedAt(ctx, l.DB)
}

func (l ResetInspector) mountIssuedAt(ctx context.Context, db queryRower) (time.Time, error) {
	var at time.Time
	if l.action != "check_mount" {
		return at, ErrReceiptConflict
	}
	err := db.QueryRowContext(ctx, `SELECT occurred_at FROM run_events
 WHERE run_id=$1 AND attempt_id=$2 AND kind='execution_call_recorded' AND payload#>>'{call,action}'='start'`,
		l.original.RunID, l.original.AttemptID).Scan(&at)
	return at, err
}
