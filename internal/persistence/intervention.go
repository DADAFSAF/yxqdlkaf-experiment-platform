package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// Prefer the frozen adapter. Old plans without one retain their original
// capability-based interpretation.
func matchesReportAdapter(step planner.ExecutionStep, adapter string, legacy contract.Ref) bool {
	if step.AdapterContract == (contract.Ref{}) {
		return step.Capability == legacy
	}
	return step.AdapterContract == (contract.Ref{ID: adapter, Version: "v1"})
}

// freezeIntervention is called in the terminal transaction after reading
// step outcomes. Only the original attempts can contribute receipt times.
// Do not include endpoint URLs, proxy addresses or handles in public reports.
func freezeIntervention(ctx context.Context, tx *sql.Tx, run string, steps map[string]planner.ExecutionStep, attempts map[string]string, fault planner.ExecutionStep, result trafficStepFact) (*evaluation.LoadIntervention, error) {
	var intent capability.LatencyIntent
	if err := json.Unmarshal(fault.Intent, &intent); err != nil {
		return nil, err
	}
	if !matchesReportAdapter(steps[intent.LoadStep], capability.HTTPLoadAdapter, capability.HTTPLoadRef) || intent.RecoveryMS <= 0 {
		return nil, errors.New("invalid frozen load dependency for report")
	}
	report := &evaluation.LoadIntervention{LoadStep: intent.LoadStep, FaultStep: fault.ID, FailureCode: result.FailureCode, RequiredRecoveryMS: intent.RecoveryMS}
	if v := result.Latency; v != nil {
		report.StableStart, report.StableEnd = v.StableStart, v.StableEnd
		report.RecoveryStart, report.RecoveryEnd = v.WindowStart, v.WindowEnd
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.step_key,e.payload->'fact'
 FROM run_events e JOIN attempts a USING(run_id,step_key,attempt_id)
 WHERE e.run_id=$1 AND e.kind='execution_receipt_recorded'
 AND ((e.step_key=$2 AND e.attempt_id=$3) OR (e.step_key=$4 AND e.attempt_id=$5))
 AND e.payload#>>'{fact,call,operation_id}'=a.operation_id
 AND e.payload#>>'{fact,call,binding_digest}'=a.binding_digest
 ORDER BY e.seq`, run, report.LoadStep, attempts[report.LoadStep], report.FaultStep, attempts[report.FaultStep])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var step string
		var body []byte
		if err := rows.Scan(&step, &body); err != nil {
			return nil, err
		}
		var f contract.ReceiptFact
		if err := json.Unmarshal(body, &f); err != nil {
			return nil, err
		}
		if f.Call.RunID != run || f.Call.StepKey != step || f.Call.AttemptID != attempts[step] || f.Call.BindingDigest != steps[step].Binding.ContractDigest {
			return nil, ErrReceiptConflict
		}
		if step == report.LoadStep {
			if report.LoadStopConfirmedAt.IsZero() && f.Snapshot != nil && f.Snapshot.Exited && f.Snapshot.Reclaimed && f.Delivery == contract.Dispatched {
				report.LoadStopConfirmedAt = f.ObservedAt
			}
			continue
		}
		if f.Call.Action == contract.ActionStart && f.Delivery == contract.Dispatched && f.StartHandle != "" && f.ErrorCode == "" && report.RuleAcceptedAt.IsZero() {
			report.RuleAcceptedAt = f.ObservedAt
		}
		if f.Call.Action == contract.ActionStop && f.Snapshot != nil && f.Snapshot.ProxyRuleMatchedAt != nil && report.RuleMatchedAt.IsZero() {
			report.RuleMatchedAt = *f.Snapshot.ProxyRuleMatchedAt
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var removalSeq int64
	if v := result.Latency; v != nil && !v.RemovedAt.IsZero() {
		removalSeq, err = removalSequence(ctx, tx, run, fault.ID, attempts[fault.ID], v.RemovedAt)
		if err != nil {
			return nil, err
		}
		if removalSeq > 0 {
			report.RemovalConfirmedAt = v.RemovedAt
		}
	}
	check, err := checkLoadWindows(ctx, tx, run, attempts, steps[report.LoadStep], fault.Binding.ContractDigest, removalSeq, report)
	if err != nil {
		return nil, err
	}
	report.Windows = &check
	if check.Status != "verified" {
		// Do not publish step-declared times as measured observations.
		report.StableStart, report.StableEnd = time.Time{}, time.Time{}
		report.RecoveryStart, report.RecoveryEnd = time.Time{}, time.Time{}
	}
	return report, nil
}
