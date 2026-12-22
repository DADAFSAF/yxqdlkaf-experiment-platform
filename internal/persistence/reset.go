package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// ResetPreparation is internal to the recovery path. No HTTP request can
// supply a site attestation, an operation identity or a protected file.
type ResetPreparation struct {
	Source                 contract.RecoveryAttempt
	Summary                artifact.Record
	Clearance              contract.ResetClearance
	Plan                   planner.PlanRef
	AttemptID, OperationID string
}

type resetPayload struct {
	Action          string                  `json:"action"`
	Machine         string                  `json:"machine_id"`
	SourceAttempt   string                  `json:"source_attempt"`
	SourceOperation string                  `json:"source_operation"`
	Clearance       contract.ResetClearance `json:"clearance"`
	Windows         ResetWindows            `json:"windows"`
}

func (b ResetPreparation) intent(plan planner.Snapshot, windows ResetWindows, now time.Time) (contract.OperationIntent, error) {
	var op contract.OperationIntent
	p := plan.Execution.Reset
	c := b.Clearance
	if p == nil || p.Route == nil || plan.PlanRef != b.Plan || b.Source.StepKey != p.Request.Step ||
		c.RunID != b.Source.RunID || c.PlanDigest != plan.Digest || c.BindingSHA256 != p.BindingSHA256 || !c.Proof.Valid() ||
		c.CheckedAt.IsZero() || c.CheckedAt.After(now) || !c.ValidUntil.After(now) ||
		b.AttemptID == b.Source.AttemptID || b.OperationID == b.Source.OperationID {
		return op, fmt.Errorf("%w: approval does not match the frozen target or validity window", ErrResetPending)
	}
	deadline := c.CheckedAt.Add(time.Duration(p.ResetBudgetMS) * time.Millisecond)
	if c.ValidUntil.Before(deadline) {
		deadline = c.ValidUntil
	}
	if !deadline.After(now) {
		return op, fmt.Errorf("%w: reset deadline elapsed", ErrResetPending)
	}
	binding, err := json.Marshal(p)
	if err != nil {
		return op, err
	}
	digest, err := auditDigest(p)
	if err != nil {
		return op, err
	}
	payload, err := json.Marshal(resetPayload{Action: "reset", Machine: p.Request.Machine.ID, SourceAttempt: b.Source.AttemptID,
		SourceOperation: b.Source.OperationID, Clearance: c, Windows: windows})
	if err != nil {
		return op, err
	}
	return contract.OperationIntent{RunID: b.Source.RunID, StepKey: b.Source.StepKey, AttemptID: b.AttemptID, AttemptNo: 1, OperationID: b.OperationID,
		Action: contract.ActionStart, Provider: p.Route.Provider, Executor: p.Route.Executor, Binding: binding, BindingDigest: digest,
		Payload: payload, RecordedAt: now, Deadline: deadline}, nil
}

// StoreReset writes the independent cleanup attempt, its evidence receipt and
// the durable read hold together. A commit error is resolved by lookup only.
func (r Runs) StoreReset(ctx context.Context, b ResetPreparation) error {
	run := b.Source.RunID
	tx, err := r.beginExecutionWrite(ctx, run)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var planID string
	err = tx.QueryRowContext(ctx, `SELECT plan_id FROM runs r WHERE run_id=$1 AND finished_at IS NULL
 AND slot_released_at IS NULL AND outcome_event_seq IS NULL AND status IN ('accepted','running')
 AND NOT `+pendingInputSQL+` AND NOT `+pendingCaseSQL+`
 AND NOT EXISTS(SELECT 1 FROM step_runs WHERE run_id=$1 AND (ended_at IS NULL OR ended_at>$2))
 AND NOT EXISTS(SELECT 1 FROM run_events c WHERE c.run_id=$1 AND c.kind='execution_call_recorded'
   AND c.payload#>>'{call,action}'='start' AND NOT EXISTS (
    SELECT 1 FROM run_events ack WHERE ack.run_id=c.run_id AND ack.step_key=c.step_key
     AND ack.attempt_id=c.attempt_id AND ack.internal_request_id=c.internal_request_id
     AND ack.kind='execution_receipt_recorded' AND ack.payload#>>'{fact,delivery}' IN ('dispatched','not_dispatched')))
 AND NOT EXISTS(SELECT 1 FROM attempts WHERE run_id=$1 AND operation_type='reset')`, run, b.Clearance.CheckedAt).Scan(&planID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: run has unfinished work or a reset reservation", ErrResetPending)
	}
	if err != nil {
		return err
	}
	plan, err := findPlan(ctx, tx, planID)
	if err != nil {
		return err
	}
	if plan.Execution.Reset == nil || plan.PlanRef != b.Plan || b.Summary.Identity != (artifact.PublicationIdentity{AttemptID: b.Source.AttemptID, OutputSlot: "summary"}) {
		return fmt.Errorf("%w: plan or producer changed", ErrResetPending)
	}
	windows, err := lockResetSource(ctx, tx, plan, b.Source, b.Summary.Ref)
	if err != nil {
		return err
	}
	var now time.Time
	if err := tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return err
	}
	op, err := b.intent(plan, windows, now.UTC())
	if err != nil {
		return err
	}
	input := artifact.ProtectedInput{Slot: "summary", Ref: b.Summary.Ref, Body: b.Summary.Body}
	digest, body, err := encodeIntent(op, []artifact.ProtectedInput{input})
	if err != nil {
		return err
	}
	if err := insertIntent(ctx, tx, op, digest, body, "reset"); err != nil {
		return err
	}
	if err := insertInputUse(ctx, tx, op, input); err != nil {
		return err
	}
	row := tx.QueryRowContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload)
 SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'reset_intent_recorded',$4,$4,
 jsonb_build_object('operation_id',$5::text,'intent_digest',$6::text,'file_id',$7::text,'version',$8::text,
 'producer_attempt',$9::text,'windows',$10::jsonb->'windows')
 FROM run_events WHERE run_id=$1 HAVING clock_timestamp()<$11 RETURNING seq`,
		run, op.StepKey, op.AttemptID, op.RecordedAt, op.OperationID, digest, input.Ref.ID, input.Ref.Version, b.Source.AttemptID, string(op.Payload), op.Deadline)
	var seq int64
	if err := row.Scan(&seq); err != nil {
		return err
	}
	return commitExecutionWrite(tx)
}

// ResetUse resolves the original reservation only. It neither authorizes
// execution nor treats an expired or lost clearance as a reason to resubmit.
func (r Runs) ResetUse(ctx context.Context, run string) (artifact.BoundUse, error) {
	var u artifact.BoundUse
	tx, err := r.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return u, err
	}
	defer tx.Rollback()
	u, err = readResetUse(ctx, tx, run)
	if err != nil {
		return u, err
	}
	return u, tx.Commit()
}

func readResetUse(ctx context.Context, tx *sql.Tx, run string) (artifact.BoundUse, error) {
	var u artifact.BoundUse
	var source string
	var windows []byte
	err := tx.QueryRowContext(ctx, `SELECT a.run_id,a.step_key,a.attempt_id,a.operation_id,u.input_slot,
 f.file_id,f.version::text,f.kind,f.schema_version,f.producer_attempt,e.payload->'windows'
 FROM attempts a JOIN artifact_uses u USING(run_id,step_key,attempt_id)
 JOIN artifacts f USING(artifact_id) JOIN run_events e USING(run_id,step_key,attempt_id)
 JOIN runs r USING(run_id) JOIN plans p USING(plan_id)
 WHERE a.run_id=$1 AND a.operation_type='reset' AND a.attempt_no=1 AND a.binding=p.snapshot->'reset'
 AND a.provider_ref=a.binding#>'{route,provider}' AND a.executor_ref=a.binding#>'{route,executor}'
 AND a.binding=a.intent#>'{intent,binding}' AND a.binding_digest=a.intent#>>'{intent,binding_digest}'
 AND a.intent#>>'{intent,payload,machine_id}'=a.binding#>>'{request,machine,id}'
 AND a.intent#>>'{intent,payload,clearance,binding_sha256}'=a.binding->>'binding_sha256'
 AND a.intent#>>'{intent,payload,clearance,run_id}'=a.run_id
 AND a.intent#>>'{intent,payload,action}'='reset' AND a.intent#>>'{intent,payload,clearance,plan_digest}'=p.digest
 AND a.intent#>>'{intent,operation_id}'=a.operation_id AND a.intent#>>'{intent,attempt_id}'=a.attempt_id
 AND e.kind='reset_intent_recorded' AND e.payload->>'operation_id'=a.operation_id
 AND e.payload->>'intent_digest'=a.intent_digest AND e.payload->'windows'=a.intent#>'{intent,payload,windows}'
 AND u.released_at IS NULL AND u.input_slot='summary' AND f.availability='available'
 AND f.kind='load-summary' AND f.schema_version='v1' AND f.file_id=e.payload->>'file_id' AND f.version::text=e.payload->>'version'
 AND f.producer_run=a.run_id AND f.producer_step=a.step_key AND f.producer_attempt=e.payload->>'producer_attempt'
 AND f.producer_output='summary' AND f.producer_attempt=a.intent#>>'{intent,payload,source_attempt}'
 AND f.sha256=a.intent#>>'{inputs,0,body,SHA256}' AND f.body_key=a.intent#>>'{inputs,0,body,Key}'
 AND f.size_bytes::text=a.intent#>>'{inputs,0,body,SizeBytes}'`, run).Scan(&u.RunID, &u.StepKey, &u.AttemptID, &u.OperationID, &u.Slot,
		&u.Ref.ID, &u.Ref.Version, &u.Kind.ID, &u.Kind.Version, &source, &windows)
	if err != nil {
		return u, err
	}
	if err := verifySummaryCompletion(ctx, tx, TrafficCompletion{RunID: run, StepKey: u.StepKey, AttemptID: source, Output: u.Ref, Slot: "summary"}); err != nil {
		return u, err
	}
	check, err := readResetWindows(ctx, tx, run, u.StepKey, source)
	if err != nil {
		return u, err
	}
	var sealed ResetWindows
	if json.Unmarshal(windows, &sealed) != nil || !check.Complete || !check.matches(sealed) {
		return u, ErrReceiptConflict
	}
	return u, nil
}
