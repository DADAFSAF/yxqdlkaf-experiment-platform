package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// LatencyEvidence reports tool cleanup and subsequent load coverage only.
// It cannot prove the business operation recovered.
type LatencyEvidence struct {
	StableStart time.Time `json:"stable_start,omitzero"`
	StableEnd   time.Time `json:"stable_end,omitzero"`
	RemovedAt   time.Time `json:"removed_at"`
	WindowStart time.Time `json:"window_start,omitzero"`
	WindowEnd   time.Time `json:"window_end,omitzero"`
}

// TrafficCompletion describes one terminal step and its observed output.
type TrafficCompletion struct {
	MiddlewarePreflight       string                    `json:",omitempty"`
	Coverage                  *contract.DatasetCoverage `json:",omitempty"`
	Latency                   *LatencyEvidence          `json:",omitempty"`
	BlockedBy                 *StepBasis                `json:",omitempty"`
	RunID, StepKey, AttemptID string
	Output                    contract.Ref
	Slot                      string
	FlowCount                 int64
	StopReason                string
	Comparison                *contract.ComparisonCounts `json:",omitempty"`
	Replay                    *evaluation.ReplayCounts
	Remote                    *evaluation.RemoteObservation
	FailureCode               string
	Skipped                   bool
	FinishedAt                time.Time
}

// CompleteTrafficStep records the original output, terminal status and input
// release together. A dependent step can consume the output after this commit.
func (r Runs) CompleteTrafficStep(ctx context.Context, c TrafficCompletion) error {
	if c.RunID == "" || c.StepKey == "" || c.FinishedAt.IsZero() || c.MiddlewarePreflight != "" && c.AttemptID == "" ||
		c.Skipped && (c.AttemptID != "" || c.FailureCode == "") ||
		c.Output.Valid() && (c.AttemptID == "" || c.Slot == "") || !c.Output.Valid() && c.Remote == nil && c.Latency == nil && c.MiddlewarePreflight == "" && c.FailureCode == "" ||
		c.Latency != nil && !validLatencyEvidence(c) ||
		c.Coverage != nil && (!c.Output.Valid() || c.Slot != "dataset" || !(contract.DatasetRequirement{MinRows: 1}).SatisfiedBy(c.Coverage)) ||
		c.Comparison != nil && (!c.Output.Valid() || c.Slot != "result" || c.FailureCode != "") ||
		c.Remote != nil && (c.AttemptID == "" || c.Remote.Step != c.StepKey || c.Remote.TaskID == "" || c.Remote.Status == "") {
		return errors.New("invalid traffic step completion")
	}
	c.FinishedAt = c.FinishedAt.UTC().Truncate(time.Microsecond)
	digest, err := auditDigest(c)
	if err != nil {
		return err
	}
	tx, err := r.beginExecutionWrite(ctx, c.RunID)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var previous string
	err = tx.QueryRowContext(ctx, `
		SELECT payload->>'digest' FROM run_events WHERE run_id=$1 AND step_key=$2 AND kind='step_finished'`,
		c.RunID, c.StepKey).Scan(&previous)
	if err == nil {
		if previous != digest {
			return errors.New("step already has a different terminal result")
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var blocker any
	if c.BlockedBy != nil {
		b, err := resolveBasis(ctx, tx, c.RunID, *c.BlockedBy)
		if err != nil {
			return err
		}
		data, err := json.Marshal(b)
		if err != nil {
			return err
		}
		blocker = string(data)
	}
	if err := verifyTrafficBoundary(ctx, tx, c); err != nil {
		return err
	}
	var evidenceID string
	if c.Output.Valid() {
		evidenceID, err = insertTrafficEvidence(ctx, tx, c)
		if err != nil {
			return err
		}
	}
	status := "succeeded"
	if c.FailureCode != "" {
		status = "failed"
	}
	if c.Skipped {
		status = "skipped"
	}
	step, err := tx.ExecContext(ctx, `
		UPDATE step_runs SET status=$3,ended_at=$4,error_code=NULLIF($5,'')
		WHERE run_id=$1 AND step_key=$2 AND ended_at IS NULL`,
		c.RunID, c.StepKey, status, c.FinishedAt, c.FailureCode)
	if err != nil {
		return err
	}
	if count, err := step.RowsAffected(); err != nil || count != 1 {
		return errors.Join(errors.New("traffic step terminal transition requires one pending or running step"), err)
	}
	facts, err := json.Marshal(trafficStepFact{FlowCount: c.FlowCount, StopReason: c.StopReason, Replay: c.Replay, Comparison: c.Comparison, Coverage: c.Coverage,
		FailureCode: c.FailureCode, Skipped: c.Skipped, EvidenceID: evidenceID, Remote: c.Remote, Latency: c.Latency})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload)
		SELECT $1,COALESCE(max(seq),0)+1,$2,NULLIF($3,''),'step_finished',$4,$4,
			jsonb_build_object('digest',$5::text,'result',$6::jsonb,'status',$7::text) || CASE WHEN $8::jsonb IS NULL THEN '{}'::jsonb ELSE jsonb_build_object('blocked_by',$8::jsonb) END
		FROM run_events WHERE run_id=$1`, c.RunID, c.StepKey, c.AttemptID, c.FinishedAt, digest, string(facts), status, blocker)
	if err != nil {
		return err
	}
	if c.Slot == "summary" {
		if err := sealResetWindows(ctx, tx, c); err != nil {
			return err
		}
	}
	return commitExecutionWrite(tx)
}

func validLatencyEvidence(c TrafficCompletion) bool {
	v := c.Latency
	if c.AttemptID == "" || c.Remote != nil || c.Output.Valid() || v.RemovedAt.IsZero() || v.RemovedAt.After(c.FinishedAt) {
		return false
	}
	if (!v.StableStart.IsZero() || !v.StableEnd.IsZero()) && (v.StableStart.IsZero() || !v.StableEnd.After(v.StableStart) || v.StableEnd.After(c.FinishedAt)) {
		return false
	}
	if c.FailureCode != "" {
		return v.WindowStart.IsZero() && v.WindowEnd.IsZero()
	}
	return !v.WindowStart.Before(v.RemovedAt) && v.WindowEnd.After(v.WindowStart) && !v.WindowEnd.After(v.StableEnd) && !v.WindowStart.Before(v.StableStart)
}

type trafficStepFact struct {
	Coverage    *contract.DatasetCoverage     `json:"dataset_coverage,omitempty"`
	Comparison  *contract.ComparisonCounts    `json:"data_comparison,omitempty"`
	Latency     *LatencyEvidence              `json:"latency,omitempty"`
	FlowCount   int64                         `json:"flow_count,omitempty"`
	StopReason  string                        `json:"stop_reason,omitempty"`
	Replay      *evaluation.ReplayCounts      `json:"replay,omitempty"`
	FailureCode string                        `json:"failure_code,omitempty"`
	Skipped     bool                          `json:"skipped,omitempty"`
	EvidenceID  string                        `json:"evidence_id,omitempty"`
	Remote      *evaluation.RemoteObservation `json:"remote_task,omitempty"`
}

func verifyTrafficBoundary(ctx context.Context, tx *sql.Tx, c TrafficCompletion) error {
	var confirmed bool
	if c.AttemptID == "" {
		err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS
			(SELECT 1 FROM attempts WHERE run_id=$1 AND step_key=$2)`, c.RunID, c.StepKey).Scan(&confirmed)
		if err != nil || !confirmed {
			return errors.Join(errors.New("step without an attempt has a recorded execution"), err)
		}
		return nil
	}
	if c.MiddlewarePreflight != "" {
		return verifyMiddlewarePreflight(ctx, tx, c)
	}
	var notDispatched, noSendIntent, summaryRecorded bool
	err := tx.QueryRowContext(ctx, `
		SELECT f.reclaimed,f.not_dispatched,
            a.external_handle IS NULL AND a.status='intent_recorded' AND f.no_calls,
            EXISTS (SELECT 1 FROM run_events e WHERE e.run_id=a.run_id AND e.step_key=a.step_key
                    AND e.attempt_id=a.attempt_id AND e.kind='load_summary_verified')
        FROM attempts a CROSS JOIN LATERAL (`+attemptFactsSQL+`) f
        WHERE a.run_id=$1 AND a.step_key=$2 AND a.attempt_id=$3 AND NOT f.identity_conflict`,
		c.RunID, c.StepKey, c.AttemptID).Scan(&confirmed, &notDispatched, &noSendIntent, &summaryRecorded)
	notDispatched = notDispatched || noSendIntent && (c.FailureCode == "recovery_not_dispatched" ||
		c.FailureCode == "dependency_lost" || c.FailureCode == "run_cancelled" || c.FailureCode == "storage_outage")
	if err != nil || !confirmed && !(notDispatched && c.FailureCode != "" && !c.Output.Valid()) {
		return errors.Join(errors.New("original process reclamation or definite non-delivery is unconfirmed"), err)
	}
	if summaryRecorded || c.Slot == "summary" {
		if err := verifySummaryCompletion(ctx, tx, c); err != nil {
			return err
		}
	}
	if c.Latency != nil {
		var verified bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_events e JOIN attempts a USING(run_id,step_key,attempt_id)
     WHERE e.run_id=$1 AND e.step_key=$2 AND e.attempt_id=$3 AND e.kind='proxy_removal_confirmed'
     AND e.observed_at<=$4 AND e.payload#>>'{absence_check,operation_id}'=a.operation_id
     AND e.payload#>>'{absence_check,handle}'=a.external_idem_key)`, c.RunID, c.StepKey, c.AttemptID, c.Latency.RemovedAt).Scan(&verified)
		if err != nil || !verified {
			return errors.Join(ErrReceiptConflict, err)
		}
	}
	if c.Remote != nil {
		facts, err := json.Marshal(c.Remote.Facts)
		if err != nil {
			return err
		}
		var verified bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM run_events e JOIN attempts a USING (run_id,step_key,attempt_id)
			WHERE e.run_id=$1 AND e.step_key=$2 AND e.attempt_id=$3
				AND e.kind='execution_receipt_recorded' AND a.external_handle #>> '{}'=$4
				AND e.payload #>> '{fact,call,action}'='inspect'
				AND e.payload #>> '{fact,snapshot,Reclaimed}'='true'
				AND e.payload #>> '{fact,snapshot,RemoteStatus}'=$5
				AND COALESCE(e.payload #> '{fact,snapshot,RemoteFacts}','null'::jsonb)=$6::jsonb)`,
			c.RunID, c.StepKey, c.AttemptID, c.Remote.TaskID, c.Remote.Status, string(facts)).Scan(&verified)
		if err != nil || !verified {
			return errors.Join(errors.New("Harness completion requires the original terminal query receipt"), err)
		}
	}
	status := "reclaimed"
	if !confirmed {
		status = "not_dispatched"
	}
	_, err = tx.ExecContext(ctx, `UPDATE attempts SET status=$4 WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3`,
		c.RunID, c.StepKey, c.AttemptID, status)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE artifact_uses SET released_at=$4,release_reason=jsonb_build_object('code','attempt_terminal')
		WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3 AND released_at IS NULL`,
		c.RunID, c.StepKey, c.AttemptID, c.FinishedAt)
	return err
}

func insertTrafficEvidence(ctx context.Context, tx *sql.Tx, c TrafficCompletion) (string, error) {
	metadata, err := json.Marshal(trafficStepFact{FlowCount: c.FlowCount, StopReason: c.StopReason, Replay: c.Replay, Comparison: c.Comparison, Coverage: c.Coverage, FailureCode: c.FailureCode})
	if err != nil {
		return "", err
	}
	var storedID string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO evidence(evidence_id,run_id,attempt_id,step_key,operation_id,artifact_id,source_ref,observed_at,fact)
		SELECT $1,a.run_id,a.attempt_id,a.step_key,a.operation_id,f.artifact_id,
			jsonb_build_object('output',$8::text),$7,$9::jsonb
		FROM attempts a JOIN artifacts f ON f.producer_run=a.run_id AND f.producer_step=a.step_key AND f.producer_attempt=a.attempt_id
		WHERE a.run_id=$2 AND a.step_key=$3 AND a.attempt_id=$4 AND f.file_id=$5 AND f.version=$6
			AND f.producer_output=$8 AND f.availability='available'
 AND (NOT $10::boolean OR (f.kind='data-comparison-result' AND f.schema_version='v1'))
 AND (NOT $11::boolean OR (f.kind='comparison-jsonl' AND f.schema_version='v1'))
		RETURNING evidence_id`, c.AttemptID+"-"+c.Slot, c.RunID, c.StepKey, c.AttemptID, c.Output.ID, c.Output.Version,
		c.FinishedAt, c.Slot, string(metadata), c.Comparison != nil, c.Coverage != nil).Scan(&storedID)
	if err != nil {
		return "", fmt.Errorf("verify and record original %s output: %w", c.Slot, err)
	}
	return storedID, nil
}

// ErrResetPending keeps the Run isolated when step completion alone cannot
// establish that the original target has been reset and is ready again.
var ErrResetPending = errors.New("reset and subsequent readiness remain unconfirmed")

// CompleteTrafficRun records the Run outcome and the first evaluation only
// after all step outcomes are durable and all inputs and resources are released.
func (r Runs) CompleteTrafficRun(ctx context.Context, runID string, hasReplay bool, finishedAt time.Time) error {
	return r.completeTrafficRun(ctx, runID, hasReplay, finishedAt, nil)
}

// CompleteResetRun closes only the attested Run through the ordinary outcome
// transaction. A retry after an uncertain commit never repeats a tool call.
func (r Runs) CompleteResetRun(ctx context.Context, proof ResetReadiness) error {
	return r.completeTrafficRun(ctx, proof.Target.RunID, false, time.Now().UTC(), &proof)
}

func (r Runs) completeTrafficRun(ctx context.Context, runID string, hasReplay bool, finishedAt time.Time, proof *ResetReadiness) error {
	tx, err := r.beginExecutionWrite(ctx, runID)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var previous sql.NullInt64
	var stopRequested, hasHarness, released bool
	var planID, decision string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(r.outcome_reason,''), r.outcome_event_seq,`+releasedRunSQL+`,r.stop_requested,r.plan_id,EXISTS(
			SELECT 1 FROM jsonb_array_elements(p.snapshot->'steps') s WHERE s #>> '{capability,id}'='agent.harness.task')
		FROM runs r JOIN plans p ON p.plan_id=r.plan_id WHERE r.run_id=$1`, runID).Scan(&decision, &previous, &released, &stopRequested, &planID, &hasHarness); err != nil {
		return err
	}
	if previous.Valid {
		if !released {
			return errors.New("original Run outcome exists without complete release evidence")
		}
		if proof != nil {
			digest, err := auditDigest(*proof)
			if err != nil {
				return err
			}
			var same bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_events
 WHERE run_id=$1 AND attempt_id=$2 AND kind='machine_ready' AND payload->>'proof_digest'=$3 AND seq<$4)`,
				runID, proof.Target.MountAttempt, digest, previous.Int64).Scan(&same)
			if err != nil {
				return err
			}
			if !same {
				return ErrReceiptConflict
			}
		}
		return nil
	}
	plan, err := findPlan(ctx, tx, planID)
	if err != nil {
		return err
	}
	// Neither ordinary completion nor startup recovery can release a reset
	// target without the original reset and new readiness evidence.
	if (plan.Execution.Reset != nil) != (proof != nil) {
		return ErrResetPending
	}
	if proof != nil {
		if err := r.releaseReset(ctx, tx, plan, *proof, finishedAt); err != nil {
			return err
		}
	}
	report, evidence, err := trafficEvaluationInputs(ctx, tx, runID, hasReplay, plan.Execution)
	if err != nil {
		return err
	}
	load := false
	for _, step := range plan.Execution.Steps {
		load = load || step.Capability == capability.HTTPLoadRef
	}
	comparison, generation := false, false
	for _, step := range plan.Execution.Steps {
		comparison = comparison || step.Capability == capability.ComparisonRef
		generation = generation || step.Capability == capability.GeneratorRef
	}
	if comparison && report.RunStatus == "completed" {
		report.Reason = "comparison_completed"
	} else if generation && report.RunStatus == "completed" {
		report.Reason = "generation_completed"
	}
	if load && report.RunStatus == "completed" {
		report.Reason = "load_completed"
	}
	if stopRequested {
		report.RunStatus, report.Reason = "cancelled", "run_cancelled"
	} else if decision != "" {
		report.RunStatus, report.Reason = "failed", decision
	} else if hasHarness && !hasReplay && report.RunStatus == "completed" {
		report.Reason = "harness_task_completed"
	}
	fixed, err := json.Marshal(report)
	if err != nil {
		return err
	}
	refs, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	rule := evaluation.RecordingRule
	if comparison {
		rule = evaluation.ComparisonRule
	} else if generation {
		rule = evaluation.GenerationRule
	} else if load {
		rule = evaluation.LoadRule
	} else if hasReplay {
		rule = evaluation.TrafficRule
	} else if hasHarness {
		rule = evaluation.HarnessRule
	}
	evaluationID := runID + "-initial"
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO evaluations (evaluation_id,run_id,rule_version,state,initial,fixed_inputs,evidence_refs,created_at)
		VALUES ($1,$2,$3,'pending',true,$4::jsonb,$5::jsonb,$6)`, evaluationID, runID, rule, string(fixed), string(refs), finishedAt); err != nil {
		return err
	}
	var check any
	if report.Intervention != nil {
		raw, err := json.Marshal(report.Intervention.Windows)
		if err != nil {
			return err
		}
		check = string(raw)
	}
	var seq int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO run_events(run_id,seq,kind,occurred_at,observed_at,payload)
		SELECT $1,COALESCE(max(seq),0)+1,'run_finished',$2,$2,
			jsonb_build_object('evaluation_id',$3::text,'status',$4::text,'reason',$5::text)
            || CASE WHEN $6::jsonb IS NULL THEN '{}'::jsonb ELSE jsonb_build_object('load_window_check',$6::jsonb) END
		FROM run_events WHERE run_id=$1 RETURNING seq`, runID, finishedAt, evaluationID, report.RunStatus, report.Reason, check).Scan(&seq)
	if err != nil {
		return err
	}
	updated, err := tx.ExecContext(ctx, `
		UPDATE runs r SET status=$2,outcome_reason=$3,outcome_event_seq=$4,finished_at=$5,slot_released_at=$5,
			cleanup=jsonb_build_object('reclaimed',true)
		WHERE run_id=$1 AND finished_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM step_runs WHERE run_id=$1 AND ended_at IS NULL)
			AND NOT `+incompleteStartSQL+`
			AND NOT `+pendingInputSQL+` AND NOT `+pendingLeaseSQL+` AND NOT `+pendingCaseSQL,
		runID, report.RunStatus, report.Reason, seq, finishedAt)
	if err != nil {
		return err
	}
	if count, err := updated.RowsAffected(); err != nil || count != 1 {
		return errors.Join(errors.New("Run terminal transition requires completed steps and confirmed released resources"), err)
	}
	if proof != nil {
		if err := confirmReleaseWindow(ctx, tx, *proof); err != nil {
			return err
		}
	}
	return commitExecutionWrite(tx)
}

func trafficEvaluationInputs(ctx context.Context, tx *sql.Tx, runID string, hasReplay bool, plan planner.Execution) (evaluation.Result, []string, error) {
	report := evaluation.Result{RunStatus: "completed", Reason: "recording_completed"}
	if hasReplay {
		report.Reason, report.Replay = "traffic_completed", &evaluation.ReplayCounts{}
	}
	if plan.ModelBudget != nil {
		report.ModelUsage = &evaluation.ModelUsage{Limit: plan.ModelBudget.Limit}
	}
	evidence := []string{}
	steps := make(map[string]planner.ExecutionStep, len(plan.Steps))
	for _, step := range plan.Steps {
		steps[step.ID] = step
		if report.Replay != nil && step.Capability == (contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}) {
			report.Replay.MissingSteps++
		}
	}
	var fault planner.ExecutionStep
	var intervention trafficStepFact
	attempts := make(map[string]string)
	rows, err := tx.QueryContext(ctx, `SELECT payload->'result',step_key,COALESCE(attempt_id,''),COALESCE(payload->>'status','') FROM run_events
        WHERE run_id=$1 AND kind='step_finished' ORDER BY seq`, runID)
	if err != nil {
		return report, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var step, attempt, localStatus string
		if err := rows.Scan(&raw, &step, &attempt, &localStatus); err != nil {
			return report, nil, err
		}
		attempts[step] = attempt
		ceiling := steps[step].Limits["model_calls"]
		var result trafficStepFact
		if err := json.Unmarshal(raw, &result); err != nil {
			return report, nil, err
		}
		if steps[step].Capability == capability.NetworkLatencyRef {
			fault, intervention = steps[step], result
		}
		if rule := steps[step].Binding.RecordAssertion; rule != nil {
			check := evaluation.RecordCheck{Step: step, AttemptID: attempt, Rule: *rule}
			if result.Remote == nil {
				check.UnavailableReason = result.FailureCode
			}
			report.Assertions = append(report.Assertions, check)
		}
		if usage := report.ModelUsage; usage != nil {
			if result.FailureCode == "model_budget_exhausted" {
				usage.Skipped++
			}
			if result.Remote != nil && ceiling > 0 {
				facts := result.Remote.Facts
				if facts == nil || facts.ModelCalls == nil || *facts.ModelCalls < 0 || *facts.ModelCalls > ceiling {
					usage.Held += ceiling
					usage.UnmeasuredTasks++
				} else {
					usage.Confirmed += *facts.ModelCalls
					usage.MeasuredTasks++
				}
			}
		}
		report.FlowCount += result.FlowCount
		if result.StopReason != "" {
			report.StopReason = result.StopReason
		}
		if result.FailureCode != "" && (!result.Skipped || result.FailureCode == "dependency_lost" || result.FailureCode == "prerequisite_unavailable" || result.FailureCode == "deadline_exceeded" || result.FailureCode == "storage_outage" || result.FailureCode == "model_budget_exhausted") &&
			(report.RunStatus == "completed" || report.Reason == "recovery_not_dispatched") {
			report.RunStatus, report.Reason = "failed", result.FailureCode
		}
		if result.Coverage != nil && result.EvidenceID != "" && steps[step].Capability == capability.GeneratorRef {
			report.Generation = append(report.Generation, evaluation.GenerationSummary{
				Step: step, Requested: result.Coverage.Requested, Reported: result.Coverage.Reported, Verified: result.Coverage.Verified,
			})
		}
		if result.Comparison != nil && result.EvidenceID != "" && steps[step].Capability == capability.ComparisonRef {
			report.DataComparison = result.Comparison
		}
		if result.EvidenceID != "" {
			evidence = append(evidence, result.EvidenceID)
		}
		if result.Remote != nil {
			remote := *result.Remote
			remote.AttemptID, remote.LocalStatus, remote.LocalErrorCode = attempt, localStatus, result.FailureCode
			report.Remote = append(report.Remote, remote)
		}
		if report.Replay != nil && steps[step].Capability == (contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}) &&
			result.Replay != nil && result.EvidenceID != "" {
			report.Replay.MissingSteps--
			report.Replay.Matched += result.Replay.Matched
			report.Replay.Mismatched += result.Replay.Mismatched
			report.Replay.Unknown += result.Replay.Unknown
			report.Replay.NotSent += result.Replay.NotSent
		}
	}
	if plan.ModelBudget != nil {
		report.Comparisons = evaluation.FreezeComparisons(plan.ModelBudget.Pairs, steps, attempts)
	}
	if err := rows.Err(); err != nil {
		return report, nil, err
	}
	if fault.ID != "" {
		report.Intervention, err = freezeIntervention(ctx, tx, runID, steps, attempts, fault, intervention)
	}
	return report, evidence, err
}

// MarkTrafficStepStarted projects the committed original handle into running status.
func (r Runs) MarkTrafficStepStarted(ctx context.Context, intent contract.OperationIntent) error {
	tx, err := r.beginExecutionWrite(ctx, intent.RunID)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var confirmed bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM attempts WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3 AND operation_id=$4
			AND external_handle IS NOT NULL)`, intent.RunID, intent.StepKey, intent.AttemptID, intent.OperationID).Scan(&confirmed); err != nil {
		return fmt.Errorf("verify committed traffic step handle: %w", err)
	}
	if !confirmed {
		return errors.New("traffic step start lacks committed original handle")
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE runs SET status='running',started_at=COALESCE(started_at,statement_timestamp()) WHERE run_id=$1 AND finished_at IS NULL`, intent.RunID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE step_runs SET status='running',effective_at=statement_timestamp() WHERE run_id=$1 AND step_key=$2 AND ended_at IS NULL`, intent.RunID, intent.StepKey); err != nil {
		return err
	}
	return commitExecutionWrite(tx)
}

// Both checks use the same statement snapshot for the attempt and the exact
// pending request. Runtime still owns deduplication and live launch authorization.
const pendingDispatch = ` AND EXISTS (
 SELECT 1 FROM run_events WHERE run_id=$1 AND internal_request_id=$8
 AND kind='execution_call_recorded' AND step_key=$2 AND attempt_id=$3 AND result_id IS NULL AND payload=$9::jsonb
) AND NOT EXISTS (
 SELECT 1 FROM run_events WHERE run_id=$1 AND internal_request_id=$8
 AND kind='execution_receipt_recorded'
)`

func dispatchPayload(call contract.ExecutionCall) (string, error) {
	if err := validateCall(call); err != nil {
		return "", err
	}
	call.Deadline = call.Deadline.UTC()
	digest, err := auditDigest(call)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(callEvent{digest, call})
	return string(payload), err
}

// ValidateStartDispatch rechecks the submitted payload and the exact committed launch request.
func (r Runs) ValidateStartDispatch(ctx context.Context, intent contract.OperationIntent, audit contract.ExecutionCall) error {
	expected := (contract.StartCall{RequestID: audit.RequestID, Intent: intent}).ExecutionCall()
	expected.Deadline = audit.Deadline
	if audit != expected || audit.Action != contract.ActionStart || audit.Deadline.After(intent.Deadline) {
		return ErrReceiptConflict
	}
	payload, err := dispatchPayload(audit)
	if err != nil {
		return err
	}
	group, err := json.Marshal(intent.SlotGroup)
	if err != nil {
		return err
	}
	var current bool
	err = r.DB.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM attempts WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3 AND operation_id=$4
			AND status='intent_recorded' AND external_handle IS NULL AND binding=$5::jsonb
			AND intent #> '{intent,payload}'=$6::jsonb AND binding_digest=$7
			AND COALESCE(intent #> '{intent,slot_group}','null'::jsonb)=$11::jsonb
 AND COALESCE(external_idem_key,'')=$10 AND ($10='' OR request_spec=$6::jsonb)`+pendingDispatch+`)`,
		intent.RunID, intent.StepKey, intent.AttemptID, intent.OperationID, string(intent.Binding), string(intent.Payload), intent.BindingDigest, audit.RequestID, payload, intent.ExternalKey, string(group)).Scan(&current)
	if err != nil {
		return fmt.Errorf("check committed start binding: %w", err)
	}
	if !current {
		return ErrReceiptConflict
	}
	return nil
}

// ValidateControlDispatch checks the exact original binding and handle without consulting a current default.
func (r Runs) ValidateControlDispatch(ctx context.Context, call contract.ControlCall) error {
	payload, err := dispatchPayload(call.ExecutionCall())
	if err != nil {
		return err
	}
	var current bool
	err = r.DB.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM attempts WHERE run_id=$1 AND step_key=$2 AND attempt_id=$3 AND operation_id=$4
			AND binding=$5::jsonb AND `+originalControlHandle+`=$6 AND $6<>'' AND binding_digest=$7`+pendingDispatch+`)`,
		call.RunID, call.StepKey, call.AttemptID, call.OperationID, string(call.Binding), call.Handle, call.BindingDigest, call.RequestID, payload).Scan(&current)
	if err != nil {
		return fmt.Errorf("check committed original control binding: %w", err)
	}
	if !current {
		return ErrReceiptConflict
	}
	return nil
}
