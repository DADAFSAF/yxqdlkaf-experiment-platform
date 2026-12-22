package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// MiddlewareLedger is scoped to one frozen registration. Instances includes
// machine role bindings, not just the display names returned by Infra.
type MiddlewareLedger struct {
	Runs                          Runs
	Binding                       json.RawMessage
	Digest                        string
	PreflightStep, DeploymentStep string
	Instances                     json.RawMessage
}

func (l MiddlewareLedger) AuthorizeMiddleware(ctx context.Context, c contract.StartCall) (contract.MiddlewareIdentity, error) {
	if c.Permit == nil || c.Intent.Action != contract.ActionStart || c.Intent.ExternalKey == "" {
		return contract.MiddlewareIdentity{}, ErrReceiptConflict
	}
	return l.CheckMiddlewareStart(ctx, c.Intent, c.ExecutionCall())
}

// CheckMiddlewareStart is also the Dispatcher gate before entering the Provider.
func (l MiddlewareLedger) CheckMiddlewareStart(ctx context.Context, op contract.OperationIntent, call contract.ExecutionCall) (contract.MiddlewareIdentity, error) {
	digest, _, err := encodeIntent(op, nil)
	if err != nil {
		return contract.MiddlewareIdentity{}, err
	}
	return l.lookup(ctx, call, op.Binding, digest)
}

func (l MiddlewareLedger) OriginalMiddleware(ctx context.Context, c contract.ControlCall) (contract.MiddlewareIdentity, error) {
	if c.Action != contract.ActionInspect || c.Handle == "" {
		return contract.MiddlewareIdentity{}, ErrReceiptConflict
	}
	return l.lookup(ctx, c.ExecutionCall(), c.Binding, "")
}

func (l MiddlewareLedger) lookup(ctx context.Context, c contract.ExecutionCall, binding json.RawMessage, intentDigest string) (contract.MiddlewareIdentity, error) {
	var m contract.MiddlewareIdentity
	if c.Provider.ID != contract.MiddlewareProvider || c.BindingDigest != l.Digest || l.PreflightStep == "" || l.DeploymentStep == "" || l.PreflightStep == l.DeploymentStep || (c.StepKey != l.PreflightStep && c.StepKey != l.DeploymentStep) {
		return m, ErrReceiptConflict
	}
	c.Deadline = c.Deadline.UTC()
	callDigest, err := auditDigest(c)
	if err != nil {
		return m, err
	}
	var instances []struct {
		ID   string `json:"instance_id"`
		Type string `json:"type"`
	}
	if json.Unmarshal(l.Instances, &instances) != nil || len(instances) == 0 {
		return m, ErrReceiptConflict
	}
	for _, instance := range instances {
		id := instance.ID
		if id == "" {
			id = instance.Type
		}
		m.Instances = append(m.Instances, id)
	}
	var parent, decision []byte
	// One statement sees the original call, accepted preflight and its last
	// inspection together. Inspection of an existing deployment remains possible
	// after cancellation or expiry, using the decision preceding that start.
	err = l.Runs.DB.QueryRowContext(ctx, `
 SELECT a.external_idem_key,COALESCE(a.external_handle#>>'{}',''),p.request_spec,d.fact
 FROM attempts a JOIN runs r USING(run_id)
 JOIN run_events e USING(run_id,step_key,attempt_id)
 LEFT JOIN attempts p ON p.run_id=a.run_id AND p.step_key=$9 AND p.operation_type='start'
 AND p.binding=a.binding AND p.binding_digest=a.binding_digest AND p.provider_ref=a.provider_ref AND p.executor_ref=a.executor_ref
 AND p.request_spec=p.intent#>'{intent,payload}' AND p.request_spec->'instances'=$10::jsonb AND p.request_spec->>'request_key'=p.external_idem_key
 AND p.external_handle=to_jsonb(a.request_spec->>'preflight_id')
 LEFT JOIN LATERAL (
 SELECT v.payload->'fact' AS fact FROM run_events v
 WHERE v.run_id=p.run_id AND v.attempt_id=p.attempt_id AND v.step_key=p.step_key
 AND v.kind='execution_receipt_recorded' AND v.payload#>>'{fact,call,action}'='inspect'
 AND v.payload#>>'{fact,call,operation_id}'=p.operation_id AND v.payload#>>'{fact,call,handle}'=p.external_handle#>>'{}'
 AND ($8<>'' OR v.seq < (SELECT min(s.seq) FROM run_events s WHERE s.run_id=a.run_id AND s.attempt_id=a.attempt_id
 AND s.kind='execution_call_recorded' AND s.payload#>>'{call,action}'='start'))
 ORDER BY v.seq DESC LIMIT 1
 ) d ON true
 WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND a.operation_id=$4
 AND a.binding_digest=$5 AND a.binding=$6::jsonb AND a.binding=$12::jsonb AND a.binding=a.intent#>'{intent,binding}' AND a.operation_type='start'
 AND e.kind='execution_call_recorded' AND e.payload->>'digest'=$7
 AND EXISTS(SELECT 1 FROM run_events proof WHERE proof.run_id=a.run_id AND proof.attempt_id=a.attempt_id
 AND proof.kind='start_intent_recorded' AND proof.payload->>'intent_digest'=a.intent_digest AND proof.seq<e.seq)
 AND a.request_spec=a.intent#>'{intent,payload}' AND a.request_spec->>'request_key'=a.external_idem_key
 AND (a.step_key<>$9 OR a.request_spec->'instances'=$10::jsonb)
 AND (($8='' AND a.external_handle=to_jsonb($11::text)) OR
 ($8<>'' AND a.intent_digest=$8 AND a.external_handle IS NULL AND a.status='intent_recorded'
 AND EXISTS(SELECT 1 FROM step_runs s WHERE s.run_id=a.run_id AND s.step_key=a.step_key AND (s.status='running' OR (s.status='pending' AND s.schedulable_at IS NOT NULL AND s.step_deadline_at>=a.deadline_at)) AND s.ended_at IS NULL)
 AND r.status IN ('accepted','running') AND NOT r.stop_requested AND r.finished_at IS NULL AND r.slot_released_at IS NULL
 AND least(r.run_deadline_at,a.deadline_at)>statement_timestamp()
 AND NOT EXISTS(SELECT 1 FROM attempts z WHERE z.run_id=a.run_id AND z.operation_type='reset')
 AND NOT EXISTS(SELECT 1 FROM run_events x WHERE x.run_id=a.run_id AND x.kind='execution_receipt_conflict')))`,
		c.RunID, c.StepKey, c.AttemptID, c.OperationID, l.Digest, string(binding), callDigest, intentDigest, l.PreflightStep, string(l.Instances), c.Handle, string(l.Binding)).Scan(&m.RequestKey, &m.Handle, &parent, &decision)
	if err != nil {
		return contract.MiddlewareIdentity{}, fmt.Errorf("verify recorded middleware call: %w", err)
	}
	m.Requests = l.Instances
	m.Kind = "middleware_preflight"
	if c.StepKey == l.PreflightStep {
		return m, nil
	}
	var original struct {
		Key string `json:"request_key"`
	}
	var fact contract.ReceiptFact
	if json.Unmarshal(parent, &original) != nil || json.Unmarshal(decision, &fact) != nil || fact.Snapshot == nil || !fact.Snapshot.Exited || fact.Snapshot.RemoteStatus != "succeeded" || fact.Delivery != contract.Dispatched || fact.ErrorCode != "" || fact.Snapshot.Preflight == nil {
		return contract.MiddlewareIdentity{}, ErrReceiptConflict
	}
	observed := fact.Snapshot.Preflight
	if observed.ID != fact.Call.Handle || (intentDigest != "" && !time.Now().Before(time.Unix(observed.ExpiresEpoch, 0))) || observed.Decision != "executable" || observed.ExpiresEpoch <= 0 || original.Key == m.RequestKey {
		return contract.MiddlewareIdentity{}, ErrReceiptConflict
	}
	m.PlanDigest = observed.PlanDigest
	if intentDigest != "" && len(m.PlanDigest) != 64 {
		return contract.MiddlewareIdentity{}, ErrReceiptConflict
	}
	m.Kind = "middleware_deployment"
	m.PreflightKey, m.PreflightID, m.Decision, m.Expires = original.Key, observed.ID, observed.Decision, time.Unix(observed.ExpiresEpoch, 0).UTC()
	return m, nil
}

// A confirmed preflight satisfies a dependency, never a resource release.
func verifyMiddlewarePreflight(ctx context.Context, tx *sql.Tx, c TrafficCompletion) error {
	if c.Output.Valid() || c.Remote != nil || c.Latency != nil || c.FailureCode != "" || c.AttemptID == "" {
		return ErrReceiptConflict
	}
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT e.payload->'fact' FROM attempts a JOIN run_events e USING(run_id,step_key,attempt_id)
 WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND a.external_handle=to_jsonb($4::text)
 AND a.provider_ref->>'id'=$5 AND a.request_spec ? 'instances'
 AND e.kind='execution_receipt_recorded' AND e.payload#>>'{fact,call,action}'='inspect'
 AND e.payload#>>'{fact,call,operation_id}'=a.operation_id ORDER BY e.seq DESC LIMIT 1`, c.RunID, c.StepKey, c.AttemptID, c.MiddlewarePreflight, contract.MiddlewareProvider).Scan(&raw)
	if err != nil {
		return err
	}
	var fact contract.ReceiptFact
	if json.Unmarshal(raw, &fact) != nil || fact.Delivery != contract.Dispatched || fact.ErrorCode != "" || fact.Call.Handle != c.MiddlewarePreflight || fact.Snapshot == nil || !fact.Snapshot.Exited || fact.Snapshot.RemoteStatus != "succeeded" {
		return ErrReceiptConflict
	}
	pre := fact.Snapshot.Preflight
	if pre == nil || len(pre.PlanDigest) != 64 || pre.ID != c.MiddlewarePreflight || pre.Decision != "executable" || !time.Now().Before(time.Unix(pre.ExpiresEpoch, 0)) {
		return ErrReceiptConflict
	}
	return nil
}
