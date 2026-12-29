package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// A stop can observe the rule before timing out on DELETE. As in Runtime,
// that match invalidates a prior absence even without an accepted DELETE.
const proxySeenSQL = `e.kind='execution_receipt_recorded' AND (
 e.payload#>>'{fact,snapshot,ProxyRuleMatchedAt}' IS NOT NULL OR
 e.payload#>>'{fact,snapshot,RemoteStatus}'='proxy_rule_present')`

// Correlated with the original attempt a. Only one decision after the last
// sighting can qualify. Earlier decisions remain in the journal for audit.
const proxyRemovalSQL = `
 SELECT proof.seq, proof.observed_at, proof.payload->>'confirmed_at' AS confirmed_at
 FROM run_events proof
 CROSS JOIN LATERAL (
   SELECT COALESCE(max(e.seq),0) AS last_seen FROM run_events e
   WHERE e.run_id=a.run_id AND e.step_key=a.step_key AND e.attempt_id=a.attempt_id
   AND (` + proxySeenSQL + `)
 ) boundary
 WHERE proof.run_id=a.run_id AND proof.step_key=a.step_key AND proof.attempt_id=a.attempt_id
 AND proof.kind='proxy_removal_confirmed' AND proof.observed_at IS NOT NULL
 AND proof.internal_request_id<>'' AND a.external_idem_key<>'' AND a.binding->>'handle_scope'='proxy-rule'
 AND CASE WHEN pg_input_is_valid(proof.payload->>'confirmed_at','timestamptz')
   THEN (proof.payload->>'confirmed_at')::timestamptz BETWEEN proof.observed_at AND proof.observed_at + interval '1 microsecond'
   ELSE false END
 AND proof.payload->'absence_check' @> jsonb_build_object(
   'run_id',a.run_id,'step_key',a.step_key,'attempt_id',a.attempt_id,'operation_id',a.operation_id,
   'binding_digest',a.binding_digest,'action','inspect','handle',a.external_idem_key,'request_id',proof.internal_request_id,
   'provider',a.provider_ref,'executor',a.executor_ref)
 AND NOT EXISTS (SELECT 1 FROM run_events other WHERE other.run_id=proof.run_id
   AND other.step_key=proof.step_key AND other.attempt_id=proof.attempt_id
   AND (other.kind='execution_receipt_conflict' OR
     (other.kind=proof.kind AND other.seq>boundary.last_seen AND other.seq<>proof.seq)))
 AND EXISTS (
   SELECT 1 FROM run_events created
   JOIN run_events issued USING(run_id,step_key,attempt_id)
   JOIN run_events asked USING(run_id,step_key,attempt_id)
   JOIN run_events answered USING(run_id,step_key,attempt_id)
   WHERE created.run_id=proof.run_id AND created.step_key=proof.step_key AND created.attempt_id=proof.attempt_id
   AND created.kind='execution_receipt_recorded'
   AND issued.kind='execution_call_recorded' AND issued.internal_request_id=created.internal_request_id
   AND issued.seq<created.seq AND issued.payload->'call'=created.payload#>'{fact,call}'
   AND created.internal_request_id=proof.payload->>'creation_evidence_request_id'
   AND issued.payload->'call' @> jsonb_build_object(
     'run_id',a.run_id,'step_key',a.step_key,'attempt_id',a.attempt_id,'operation_id',a.operation_id,
     'binding_digest',a.binding_digest,'provider',a.provider_ref,'executor',a.executor_ref,'request_id',created.internal_request_id)
   AND issued.payload#>'{call,tool}' IS NOT DISTINCT FROM asked.payload#>'{call,tool}'
   AND created.payload#>>'{fact,result_id}'=created.result_id
   AND ((created.payload#>>'{fact,call,action}'='start'
     AND created.payload#>>'{fact,delivery}'='dispatched' AND created.payload#>'{fact,error_code}' IS NULL
     AND created.payload#>>'{fact,start_handle}'=a.external_idem_key)
    OR (created.payload#>>'{fact,call,action}' IN ('stop','inspect')
     AND created.payload#>>'{fact,call,handle}'=a.external_idem_key
     AND (pg_input_is_valid(created.payload#>>'{fact,snapshot,ProxyRuleMatchedAt}','timestamptz') OR
       (created.payload#>>'{fact,delivery}'='dispatched' AND created.payload#>'{fact,error_code}' IS NULL
        AND created.payload#>>'{fact,snapshot,RemoteStatus}'='proxy_rule_present'))))
   AND asked.kind='execution_call_recorded' AND asked.internal_request_id=proof.internal_request_id
   AND asked.payload->'call'=proof.payload->'absence_check'
   AND answered.kind='execution_receipt_recorded' AND answered.internal_request_id=proof.internal_request_id
   AND answered.payload#>'{fact,call}'=asked.payload->'call' AND answered.payload#>>'{fact,result_id}'=answered.result_id
   AND answered.payload#>>'{fact,delivery}'='dispatched' AND answered.payload#>'{fact,error_code}' IS NULL
   AND answered.payload#>>'{fact,snapshot,RemoteStatus}'='proxy_rule_absent'
   AND created.seq>=boundary.last_seen AND created.seq<asked.seq AND asked.seq<answered.seq AND answered.seq<proof.seq)`

// The timestamp returned to Runtime is taken after commit. Keep the precise
// JSON timestamp for comparisons at a window boundary (SQL stores microseconds).
func removalSequence(ctx context.Context, tx *sql.Tx, run, step, attempt string, removed time.Time) (int64, error) {
	var seq int64
	var observed time.Time
	var stamp string
	err := tx.QueryRowContext(ctx, `SELECT p.seq,p.observed_at,p.confirmed_at
 FROM attempts a CROSS JOIN LATERAL (`+proxyRemovalSQL+`) p
 WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3`, run, step, attempt).Scan(&seq, &observed, &stamp)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	confirmed, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil || confirmed.IsZero() || !confirmed.Truncate(time.Microsecond).Equal(observed) || confirmed.After(removed) {
		return 0, nil
	}
	return seq, nil
}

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
	rows, err := tx.QueryContext(ctx, `SELECT kind,payload,COALESCE((`+proxySeenSQL+`),false) FROM run_events e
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
		var seen bool
		if err := rows.Scan(&kind, &body, &seen); err != nil {
			return err
		}
		if kind == executionConflictEvent {
			return ErrReceiptConflict
		}
		if kind == "proxy_removal_confirmed" {
			confirmed = true
			continue
		}
		if seen {
			confirmed = false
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
	now := time.Now().UTC()
	if !confirmed {
		// The proof embeds the exact JSON call recorded by recordCall.
		check.Deadline = check.Deadline.UTC()
		payload := map[string]any{"creation_evidence_request_id": creation, "absence_check": check, "confirmed_at": now}
		if err := appendExecutionEvent(ctx, tx, check, "proxy_removal_confirmed", "", now, payload); err != nil {
			return err
		}
	}
	seq, err := removalSequence(ctx, tx, check.RunID, check.StepKey, check.AttemptID, now)
	if err != nil {
		return err
	}
	if seq <= 0 {
		return ErrReceiptConflict
	}
	if confirmed {
		return nil
	}
	return commitExecutionWrite(tx)
}
