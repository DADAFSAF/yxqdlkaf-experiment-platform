package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// RecoveryAttempts lists original attempts for one already-isolated Run.
// The caller classifies and reconciles the records before reopening admission.
func (r Runs) RecoveryAttempts(ctx context.Context, runID string) ([]contract.RecoveryAttempt, error) {
	return listRecoveryAttempts(ctx, r.DB, runID)
}

const startNotDispatchedSQL = `COALESCE(bool_or(e.kind='execution_receipt_recorded' AND c.payload #>> '{call,action}'='start'
        AND e.payload #>> '{fact,delivery}'='not_dispatched'),false)`

// attemptFactsSQL is correlated with attempts a. Keep conflicting events in
// the aggregate: filtering them out could turn a disputed start into no send.
// Every receipt must repeat the preceding registered call, including its handle.
const attemptFactsSQL = `
 SELECT count(*)=0 AS no_calls,
    min((e.payload #>> '{call,cleanup_deadline}')::timestamptz) FILTER (WHERE e.kind='execution_call_recorded' AND e.payload#>'{call,recovery_id}' IS NULL) AS cleanup_deadline,
    min(e.observed_at) FILTER (WHERE c.payload#>'{call,recovery_id}' IS NULL AND ` + taskReleaseSQL + `) AS release_observed_at,
    COALESCE(bool_or(e.kind='execution_call_recorded' AND c.payload #>> '{call,action}'='start'),false) AS start_recorded,
    COALESCE(bool_or(e.kind='execution_call_recorded' AND c.payload #>> '{call,action}'='stop' AND c.payload#>'{call,recovery_id}' IS NULL),false) AS stop_recorded,
    COALESCE(bool_or(e.kind='execution_receipt_recorded' AND c.payload #>> '{call,action}'='stop' AND c.payload#>'{call,recovery_id}' IS NULL
        AND e.payload #>> '{fact,delivery}'='dispatched' AND e.payload #>> '{fact,error_code}' IS NULL),false) AS stop_accepted,
    COALESCE(bool_or(CASE WHEN a.binding->>'handle_scope' IN ('http-task','http-task-lookup')
        THEN ` + taskExitSQL + `
        ELSE e.kind='execution_receipt_recorded' AND c.payload #>> '{call,action}'='inspect'
        AND e.payload #>> '{fact,delivery}'='dispatched' AND e.payload #> '{fact,snapshot,Exited}'='true'::jsonb END),false) AS exit_observed,
    ` + startNotDispatchedSQL + ` AS not_dispatched,
    COALESCE(max(e.payload #>> '{fact,error_code}') FILTER (
       WHERE e.kind='execution_receipt_recorded' AND c.payload #>> '{call,action}'='start'
         AND e.payload #>> '{fact,delivery}'='not_dispatched'),'') AS start_error_code,
    COALESCE((array_agg(CASE WHEN e.payload#>>'{fact,snapshot,image_unavailable}'='true' THEN 'image_unavailable'
        ELSE e.payload#>>'{fact,snapshot,tool_failure}' END ORDER BY e.seq DESC)
        FILTER (WHERE e.kind='execution_receipt_recorded' AND ` + reclaimedSnapshotSQL + ` AND (e.payload#>>'{fact,snapshot,image_unavailable}'='true'
            OR e.payload#>>'{fact,snapshot,tool_failure}' IS NOT NULL)))[1],'') AS tool_failure,
    CASE WHEN a.binding->>'handle_scope'='proxy-rule' THEN EXISTS(` + proxyRemovalSQL + `)
    WHEN a.binding->>'handle_scope' IN ('http-task','http-task-lookup')
      THEN COALESCE(bool_or(c.payload#>'{call,recovery_id}' IS NULL AND ` + taskReleaseSQL + `),false)
    ELSE COALESCE(bool_or(e.kind='execution_receipt_recorded' AND ` + reclaimedSnapshotSQL + `),false) END AS reclaimed,
    COALESCE((array_agg(e.payload #>> '{call,wait_failure}' ORDER BY e.seq) FILTER (
        WHERE e.kind='execution_call_recorded' AND (e.payload #>> '{call,action}'='stop' OR (a.binding->>'handle_scope' IN ('http-task','http-task-lookup') AND e.payload #>> '{call,action}'='inspect'))
        AND e.payload #>> '{call,wait_failure}' IS NOT NULL))[1],'') AS wait_failure,
    COALESCE(bool_or((
        c.payload->'call' @> jsonb_build_object(
            'run_id',a.run_id,'step_key',a.step_key,'attempt_id',a.attempt_id,'operation_id',a.operation_id,
            'provider',a.provider_ref,'executor',a.executor_ref,'binding_digest',a.binding_digest,
            'request_id',e.internal_request_id)
        AND (c.payload #> '{call,tool}' IS NULL OR c.payload #> '{call,tool}'=a.binding->'provider')
        AND (c.payload #>> '{call,action}'='start' OR (
 a.binding->>'handle_scope'='http-task-lookup' AND a.external_idem_key=a.operation_id
 AND c.payload #>> '{call,action}'='inspect' AND c.payload #>> '{call,handle}'='lookup:'||a.operation_id) OR (
            c.payload #>> '{call,action}' IN ('inspect','stop') AND c.payload #>> '{call,handle}'= (` + originalControlHandle + `)))
        AND (e.kind='execution_call_recorded' OR (
            c.seq<e.seq AND e.payload #> '{fact,call}'=c.payload->'call'
            AND e.payload #>> '{fact,result_id}'=e.result_id
 AND (e.payload #> '{fact,snapshot,resolved_handle}' IS NULL OR (
 a.binding->>'handle_scope'='http-task-lookup' AND c.payload #>> '{call,action}'='inspect'
 AND c.payload #>> '{call,handle}'='lookup:'||a.operation_id AND e.payload #>> '{fact,delivery}'='dispatched'
 AND e.payload #> '{fact,snapshot,resolved_handle}'=a.external_handle))
            AND (e.payload #> '{fact,start_handle}' IS NULL OR (
                c.payload #>> '{call,action}'='start' AND e.payload #>> '{fact,delivery}'='dispatched'
                AND e.payload #> '{fact,start_handle}'=a.external_handle))))
    ) IS NOT TRUE),false)
    OR (a.external_handle IS NOT NULL AND NOT COALESCE(bool_or(
        e.kind='execution_receipt_recorded' AND (e.payload #> '{fact,start_handle}'=a.external_handle OR e.payload #> '{fact,snapshot,resolved_handle}'=a.external_handle)),false))
    OR count(*) FILTER (WHERE e.kind='execution_call_recorded' AND c.payload #>> '{call,action}'='start') > 1
    OR (a.binding->>'handle_scope' IN ('http-task','http-task-lookup') AND count(*)>0
        AND (COALESCE(a.operation_id,'')='' OR count(*) FILTER (WHERE e.kind='execution_call_recorded' AND c.payload #>> '{call,action}'='start')=0))
    OR (a.operation_type='start' AND ` + startNotDispatchedSQL + ` AND (
        a.external_handle IS NOT NULL OR COALESCE(bool_or(` + observedOriginalTaskSQL + `
        OR (e.kind='execution_receipt_recorded' AND c.payload #>> '{call,action}'='start'
            AND e.payload #>> '{fact,delivery}'='dispatched')),false)))
    OR (a.binding->>'handle_scope' IN ('http-task','http-task-lookup') AND
        count(DISTINCT e.payload#>>'{fact,snapshot,RemoteStatus}') FILTER (WHERE c.payload#>'{call,recovery_id}' IS NULL AND ` + taskExitSQL + `) > 1)
    AS identity_conflict
 FROM run_events e LEFT JOIN run_events c
   ON c.run_id=e.run_id AND c.step_key=e.step_key AND c.attempt_id=e.attempt_id
   AND c.kind='execution_call_recorded' AND c.internal_request_id=e.internal_request_id
 WHERE e.run_id=a.run_id AND e.step_key=a.step_key AND e.attempt_id=a.attempt_id
   AND e.kind IN ('execution_call_recorded','execution_receipt_recorded')`

func listRecoveryAttempts(ctx context.Context, db recoveryQuerier, runID string) ([]contract.RecoveryAttempt, error) {
	return batchRecoveryAttempts(ctx, db, []string{runID})
}

func batchRecoveryAttempts(ctx context.Context, db recoveryQuerier, ids []string) ([]contract.RecoveryAttempt, error) {
	rows, err := db.QueryContext(ctx, `
  SELECT a.run_id,a.step_key,a.attempt_id,a.operation_id,a.operation_type,a.status,a.provider_ref,a.executor_ref,
			a.binding_digest,a.binding,COALESCE(a.external_handle #>> '{}',''),a.deadline_at,
            (SELECT min(observed_at) FROM run_events WHERE run_id=a.run_id AND kind='run_stop_requested'), f.release_observed_at,f.cleanup_deadline,
			f.start_recorded,f.stop_recorded,f.stop_accepted,f.exit_observed,f.not_dispatched,f.start_error_code,f.tool_failure,f.reclaimed,f.wait_failure,f.identity_conflict,
			CASE WHEN f.reclaimed AND a.binding->>'handle_scope'='proxy-rule' THEN
				(SELECT proof.payload->>'confirmed_at' FROM run_events proof
				 WHERE proof.run_id=a.run_id AND proof.step_key=a.step_key AND proof.attempt_id=a.attempt_id
				   AND proof.kind='proxy_removal_confirmed' ORDER BY proof.seq DESC LIMIT 1) END
		FROM attempts a CROSS JOIN LATERAL (`+attemptFactsSQL+`) f WHERE a.run_id=ANY($1::text[]) ORDER BY a.run_id,a.step_key,a.attempt_no,a.operation_type`, ids)
	if err != nil {
		return nil, fmt.Errorf("query original attempts: %w", err)
	}
	defer rows.Close()
	result := make([]contract.RecoveryAttempt, 0)
	for rows.Next() {
		var attempt contract.RecoveryAttempt
		var provider, executor []byte
		var proxyConfirmedAt *string
		if err := rows.Scan(&attempt.RunID, &attempt.StepKey, &attempt.AttemptID, &attempt.OperationID, &attempt.OperationType, &attempt.Status,
			&provider, &executor, &attempt.BindingDigest, &attempt.Binding, &attempt.Handle, &attempt.Deadline, &attempt.StopRequestedAt, &attempt.ReleaseObservedAt, &attempt.CleanupDeadline,
			&attempt.StartRecorded, &attempt.StopRecorded, &attempt.StopAccepted, &attempt.ExitObserved, &attempt.NotDispatched, &attempt.StartErrorCode, &attempt.ToolFailure, &attempt.Reclaimed, &attempt.WaitFailure, &attempt.IdentityConflict, &proxyConfirmedAt); err != nil {
			return nil, fmt.Errorf("read original attempt: %w", err)
		}
		if err := json.Unmarshal(provider, &attempt.Provider); err != nil {
			return nil, fmt.Errorf("decode original provider reference: %w", err)
		}
		if err := json.Unmarshal(executor, &attempt.Executor); err != nil {
			return nil, fmt.Errorf("decode original executor reference: %w", err)
		}
		// Only the unique proof verified by attemptFactsSQL can supply this
		// timestamp. The JSON retains the precision needed by removalSequence.
		if proxyConfirmedAt != nil {
			confirmed, err := time.Parse(time.RFC3339Nano, *proxyConfirmedAt)
			if err != nil || confirmed.IsZero() {
				attempt.IdentityConflict = true
			} else {
				attempt.ReleaseObservedAt = &confirmed
			}
		}
		if attempt.IdentityConflict {
			attempt.Reclaimed = false
			attempt.ReleaseObservedAt = nil
		}
		attempt.Deadline = attempt.Deadline.UTC()
		result = append(result, attempt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read original attempt list: %w", err)
	}
	return result, nil
}

type recoveryQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// RecoverySnapshot reads all runs whose original status, release or anomalies
// still require isolation, plus their original attempts, in one read snapshot.
func (r Runs) RecoverySnapshot(ctx context.Context) ([]contract.RecoveryRun, error) {
	tx, err := r.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin recovery snapshot: %w", err)
	}
	defer tx.Rollback()
	runs, err := listRecoveryRuns(ctx, tx)
	if err != nil {
		return nil, err
	}
	if len(runs) > 0 {
		ids := make([]string, len(runs))
		byID := make(map[string]*contract.RecoveryRun, len(runs))
		for i := range runs {
			ids[i] = runs[i].RunID
			byID[ids[i]] = &runs[i]
			runs[i].Attempts = []contract.RecoveryAttempt{}
		}
		attempts, err := batchRecoveryAttempts(ctx, tx, ids)
		if err != nil {
			return nil, err
		}
		for _, a := range attempts {
			run := byID[a.RunID]
			run.Attempts = append(run.Attempts, a)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("confirm recovery snapshot: %w", err)
	}
	return runs, nil
}

// A machine check counts only when the original inspect call and its ready
// receipt agree. Materialize just the reset step once for both queries so
// the planner need not join the same event history twice.
const readyInspectionSQL = `(SELECT a.run_id,a.step_key,a.attempt_id,q.internal_request_id,intent.seq AS intended,result.seq AS received
 FROM attempts a JOIN run_events intent USING(run_id,step_key,attempt_id)
 JOIN run_events issued USING(run_id,step_key,attempt_id)
 JOIN run_events ack USING(run_id,step_key,attempt_id)
 JOIN run_events q ON q.run_id=a.run_id AND q.step_key=a.step_key AND q.attempt_id=a.attempt_id
 JOIN run_events result ON result.run_id=q.run_id AND result.step_key=q.step_key AND result.attempt_id=q.attempt_id
 AND result.internal_request_id=q.internal_request_id
 WHERE a.run_id=reset.run_id AND a.step_key=reset.step_key
 AND ` + machineStartSQL + `
 AND issued.payload#>>'{call,operation_id}'=a.operation_id
 AND ack.payload#>'{fact,start_handle}'=a.external_handle
 AND ack.payload#>>'{fact,delivery}'='dispatched' AND COALESCE(ack.payload#>>'{fact,error_code}','')='' AND ack.seq<q.seq
 AND result.payload#>>'{fact,delivery}'='dispatched' AND COALESCE(result.payload#>>'{fact,error_code}','')=''
 AND (a.operation_type='reset' OR (a.operation_type='check_mount'
 AND result.payload#>'{fact,snapshot,Mount}' @> '{"health":"healthy","root_lvm":true}'::jsonb
 AND result.payload#>>'{fact,snapshot,Mount,root_uuid}'=a.binding#>>'{expected_mount,root_uuid}'
 AND result.payload#>>'{fact,snapshot,Mount,status}'=a.binding#>>'{expected_mount,mount_status}'))
 AND q.kind='execution_call_recorded' AND result.kind='execution_receipt_recorded'
 AND q.seq<result.seq AND q.payload->'call'=result.payload#>'{fact,call}'
 AND q.payload#>>'{call,action}'='inspect' AND q.payload#>>'{call,request_id}'=q.internal_request_id
 AND q.payload#>>'{call,operation_id}'=a.operation_id AND q.payload#>'{call,handle}'=a.external_handle
 AND result.result_id=result.payload#>>'{fact,result_id}' AND result.payload#>>'{fact,snapshot,RemoteStatus}'='ready')`

// A Run-level cleanup flag cannot replace the original step's release facts.
// Machine operations have a separate paired readiness proof below.
const incompleteStartSQL = `EXISTS (
 SELECT 1 FROM attempts a CROSS JOIN LATERAL (` + attemptFactsSQL + `) f
 WHERE a.run_id=r.run_id AND a.operation_type='start'
 AND (f.identity_conflict OR NOT EXISTS (
    SELECT 1 FROM step_runs s JOIN run_events done USING(run_id,step_key)
    WHERE s.run_id=a.run_id AND s.step_key=a.step_key AND done.attempt_id=a.attempt_id
    AND done.kind='step_finished' AND (r.outcome_event_seq IS NULL OR done.seq<r.outcome_event_seq)
    AND done.occurred_at=s.ended_at AND done.payload->>'status'=s.status
    AND ((a.status='reclaimed' AND f.reclaimed)
      OR (a.status='not_dispatched' AND a.external_handle IS NULL AND s.error_code IS NOT NULL
          AND (f.not_dispatched OR (f.no_calls AND s.error_code IN
             ('recovery_not_dispatched','dependency_lost','run_cancelled','storage_outage'))))))))`

// terminalProofSQL expects the runs alias r. A populated sequence may
// still reference a different kind of event in the same Run.
const terminalProofSQL = `(r.status IN ('completed','failed','cancelled')
 AND r.finished_at IS NOT NULL AND r.slot_released_at IS NOT NULL AND r.slot_released_at>=r.finished_at
 AND r.cleanup @> '{"reclaimed":true}'::jsonb
 AND EXISTS (SELECT 1 FROM run_events terminal
  WHERE terminal.run_id=r.run_id AND terminal.seq=r.outcome_event_seq
    AND terminal.kind='run_finished' AND terminal.payload->>'status'=r.status
    AND EXISTS (SELECT 1 FROM evaluations first_eval WHERE first_eval.run_id=r.run_id
      AND first_eval.initial AND terminal.payload->'evaluation_id'=to_jsonb(first_eval.evaluation_id))
    AND terminal.occurred_at=r.finished_at
    AND (terminal.payload->>'reason') IS NOT DISTINCT FROM r.outcome_reason)
 AND NOT EXISTS (SELECT 1 FROM step_runs s WHERE s.run_id=r.run_id AND s.ended_at IS NULL)
 AND NOT ` + incompleteStartSQL + `
 AND (NOT EXISTS (SELECT 1 FROM plans p WHERE p.plan_id=r.plan_id AND p.snapshot ? 'reset')
      OR EXISTS (SELECT 1 FROM attempts a WHERE a.run_id=r.run_id AND a.operation_type='reset'))
 AND NOT EXISTS(
   SELECT 1 FROM attempts reset WHERE reset.run_id=r.run_id AND reset.operation_type='reset'
   AND (reset.status<>'reclaimed' OR NOT EXISTS(
     WITH checks AS MATERIALIZED ` + readyInspectionSQL + `
     SELECT 1 FROM run_events ready JOIN attempts probe USING(run_id,step_key,attempt_id)
     JOIN checks reset_check ON reset_check.run_id=reset.run_id
       AND reset_check.step_key=reset.step_key AND reset_check.attempt_id=reset.attempt_id
       AND reset_check.internal_request_id=ready.payload->>'reset_query'
     JOIN checks mount_check ON mount_check.run_id=probe.run_id
       AND mount_check.step_key=probe.step_key AND mount_check.attempt_id=probe.attempt_id
       AND mount_check.internal_request_id=ready.payload->>'mount_query'
     JOIN artifact_uses hold ON hold.run_id=reset.run_id AND hold.step_key=reset.step_key
       AND hold.attempt_id=reset.attempt_id AND hold.input_slot='summary'
     WHERE ready.run_id=r.run_id AND ready.step_key=reset.step_key AND ready.kind='machine_ready'
     AND hold.released_at IS NOT NULL AND hold.release_reason->>'code'='machine_ready'
     AND hold.release_reason->>'event_seq'=ready.seq::text
     AND hold.release_reason->>'proof_digest'=ready.payload->>'proof_digest'
     AND ready.seq<r.outcome_event_seq AND ready.payload->>'reset_attempt'=reset.attempt_id
     AND ready.payload->>'proof_digest' ~ '^[0-9a-f]{64}$' AND probe.operation_type='check_mount'
     AND ready.payload#>>'{proof,id}'<>'' AND ready.payload#>>'{proof,version}'<>''
     AND EXISTS(SELECT 1 FROM plans p WHERE p.plan_id=r.plan_id AND p.snapshot->'reset'=reset.binding)
     AND probe.binding=reset.binding AND probe.external_handle<>reset.external_handle
     AND probe.intent#>>'{intent,payload,reset_attempt}'=reset.attempt_id
     AND probe.intent#>>'{intent,payload,reset_result_request}'=reset_check.internal_request_id
     AND reset_check.received<mount_check.intended AND mount_check.received<ready.seq
     AND probe.status='reclaimed'))))`

const pendingLeaseSQL = `EXISTS (SELECT 1 FROM resource_leases l WHERE l.owner_run=r.run_id AND
 (l.released_at IS NULL OR l.release_state <> 'released'))`
const pendingInputSQL = `EXISTS (SELECT 1 FROM artifact_uses u WHERE u.run_id=r.run_id AND u.released_at IS NULL)`
const pendingCaseSQL = `EXISTS (SELECT 1 FROM run_recovery_cases c WHERE c.run_id=r.run_id AND c.closed_at IS NULL)`
const originalReleaseSQL = terminalProofSQL + " AND NOT " + pendingLeaseSQL + " AND NOT " + pendingInputSQL
const releasedRunSQL = originalReleaseSQL + " AND NOT " + pendingCaseSQL

func listRecoveryRuns(ctx context.Context, db recoveryQuerier) ([]contract.RecoveryRun, error) {
	// Both the filter and result need the same correlated release proofs.
	// Compute them once per Run in this read snapshot.
	rows, err := db.QueryContext(ctx, `
  WITH recovery_flags AS MATERIALIZED (
			SELECT r.run_id, r.plan_id, r.status,
				NOT `+terminalProofSQL+` AS terminal_incomplete,
                `+pendingLeaseSQL+` AS unreleased_resources,
                `+pendingInputSQL+` AS unreleased_inputs,
                `+pendingCaseSQL+` AS open_recovery_case
			FROM runs r
		)
		SELECT run_id,plan_id,status,terminal_incomplete,unreleased_resources,unreleased_inputs,open_recovery_case,coalesce(t.traceparent,''),coalesce(t.tracestate,'') FROM recovery_flags f
 LEFT JOIN LATERAL (SELECT traceparent,tracestate FROM requests WHERE operation='submit' AND run_id=f.run_id ORDER BY accepted_at,request_id LIMIT 1) t ON true
		WHERE terminal_incomplete OR unreleased_resources OR unreleased_inputs OR open_recovery_case ORDER BY run_id`)
	if err != nil {
		return nil, fmt.Errorf("query isolated runs: %w", err)
	}
	defer rows.Close()
	result := make([]contract.RecoveryRun, 0)
	for rows.Next() {
		var run contract.RecoveryRun
		if err := rows.Scan(&run.RunID, &run.PlanID, &run.Status, &run.TerminalIncomplete, &run.UnreleasedResources,
			&run.UnreleasedInputs, &run.OpenRecoveryCase, &run.Traceparent, &run.Tracestate); err != nil {
			return nil, fmt.Errorf("decode isolated run: %w", err)
		}
		result = append(result, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read isolated runs: %w", err)
	}
	return result, nil
}

// UnfinishedTrafficSteps reads steps that have no committed terminal state.
func (r Runs) UnfinishedTrafficSteps(ctx context.Context, runID string) (map[string]bool, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT step_key FROM step_runs WHERE run_id=$1 AND ended_at IS NULL`, runID)
	if err != nil {
		return nil, fmt.Errorf("read unfinished steps: %w", err)
	}
	defer rows.Close()
	pending := make(map[string]bool)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		pending[key] = true
	}
	return pending, rows.Err()
}
