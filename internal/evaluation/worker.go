// Package evaluation builds reports from committed facts without executing tools.
package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

const (
	// LoadRule assesses HTTP load evidence without inferring business success.
	LoadRule = "http-load-v1"
	// RecordingRule identifies the frozen evaluation contract for HTTP recording.
	RecordingRule = "http-recording-v1"
	HTTPTaskRule  = "http-task-v1"
	// TrafficRule compares recorded and observed HTTP statuses from replay.
	TrafficRule = "http-traffic-v1"
	// HarnessRule reports verified state from the original registered task.
	HarnessRule = "harness-task-v1"
	// ComparisonRule assesses the supplied dataset scope without inferring target writes.
	ComparisonRule = "data-comparison-v1"
	// GenerationRule assesses file generation over the requested row scope.
	GenerationRule = "data-generation-v1"
	// MaxAttempts bounds evaluation computation attempts across process restarts.
	MaxAttempts = 3
)

// Job holds the immutable input of an evaluation.
type Job struct {
	ID          string
	RunID       string
	Rule        string
	FixedInputs json.RawMessage
	EvidenceIDs []string
}

// Evidence connects a fixed Run evidence ID to its original artifact version.
type Evidence struct {
	ID      string       `json:"evidence_id"`
	StepKey string       `json:"step_key,omitempty"`
	File    contract.Ref `json:"file"`
}

// Dimension preserves separate evaluation conclusions.
type Dimension struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// EvidenceResult retains the fixed reference and its availability at evaluation.
type EvidenceResult struct {
	Evidence
	Status string `json:"status"`
	// The original reference remains visible, but was not bound to this evaluation.
	BindingMissing bool `json:"binding_missing,omitempty"`
}

// ValidSnapshot checks admission state. Only a worker that has opened the
// original file can produce a verified result.
func (e EvidenceResult) ValidSnapshot() bool {
	if e.ID == "" || e.BindingMissing && e.Status != "missing" {
		return false
	}
	switch e.Status {
	case "missing":
		return true
	case "available", "expired", "cleanup_pending", "excluded_from_backup", "corrupt", "unavailable":
		return e.File.Valid()
	default:
		return false
	}
}

// ReplayCounts summarizes the disposition of entries in a replay result.
type ReplayCounts struct {
	MissingSteps int `json:"missing_steps,omitempty"`
	Matched      int `json:"matched"`
	Mismatched   int `json:"mismatched"`
	Unknown      int `json:"unknown"`
	NotSent      int `json:"not_sent"`
}

// RemoteObservation describes a terminal read of the original remote task.
type RemoteObservation struct {
	AttemptID      string                `json:"attempt_id,omitempty"`
	LocalStatus    string                `json:"local_status,omitempty"`
	LocalErrorCode string                `json:"local_error_code,omitempty"`
	Step           string                `json:"step_key"`
	TaskID         string                `json:"harness_run_id,omitempty"`
	OperationID    string                `json:"task_id,omitempty"`
	Status         string                `json:"status"`
	Facts          *contract.RemoteFacts `json:"facts,omitempty"`
}

// ModelUsage separates verified calls from reservations lacking final counts.
type ModelUsage struct {
	Limit           int64           `json:"limit"`
	Confirmed       int64           `json:"confirmed_calls"`
	Held            int64           `json:"held_calls"`
	MeasuredTasks   int             `json:"measured_tasks"`
	UnmeasuredTasks int             `json:"unmeasured_tasks"`
	Skipped         int             `json:"skipped_for_budget"`
	TestedTasks     *ModelCallUsage `json:"tested_tasks,omitempty"`
	ScoringTasks    *ModelCallUsage `json:"scoring_tasks,omitempty"`
}

// ModelCallUsage reports the known and retained calls for one task role.
type ModelCallUsage struct {
	Confirmed  int64 `json:"confirmed_calls"`
	Held       int64 `json:"held_calls"`
	Measured   int   `json:"measured_tasks"`
	Unmeasured int   `json:"unmeasured_tasks"`
}

// GenerationSummary reports requested, self-reported and verified row counts.
type GenerationSummary struct {
	Step      string `json:"step_key"`
	Requested int    `json:"requested"`
	Reported  int    `json:"reported"`
	Verified  int    `json:"verified"`
}

// SampleBlocker is the public part of a decision, excluding artifact and key data.
type SampleBlocker struct {
	Step      string                     `json:"step_key"`
	Input     string                     `json:"input,omitempty"`
	ErrorCode string                     `json:"error_code,omitempty"`
	Shortfall *contract.DatasetShortfall `json:"coverage_gap,omitempty"`
}

// SampleStep records the terminal facts for a scoped replay and its comparison.
type SampleStep struct {
	BlockedBy   *SampleBlocker `json:"blocked_by,omitempty"`
	Step        string         `json:"step_key"`
	Role        string         `json:"role"`
	Status      string         `json:"status"`
	FailureCode string         `json:"failure_code,omitempty"`
	EvidenceID  string         `json:"evidence_id,omitempty"`
}

// Result is the pinned report body computed under one saved rule.
type Result struct {
	SampleChain    []SampleStep               `json:"sample_chain,omitempty"`
	Generation     []GenerationSummary        `json:"data_generation,omitempty"`
	DataComparison *contract.ComparisonCounts `json:"data_comparison,omitempty"`
	Intervention   *LoadIntervention          `json:"load_intervention,omitempty"`
	MinimumFlows   *int64                     `json:"minimum_flows,omitempty"`
	Pinned         []EvidenceResult           `json:"evidence_snapshot,omitempty"`
	ThroughSeq     int64                      `json:"through_seq,omitempty"`
	Comparisons    []TaskComparison           `json:"comparisons,omitempty"`
	Assertions     []RecordCheck              `json:"record_assertions,omitempty"`
	ModelUsage     *ModelUsage                `json:"model_usage,omitempty"`
	RunStatus      string                     `json:"run_status"`
	Reason         string                     `json:"reason"`
	FlowCount      int64                      `json:"flow_count"`
	StopReason     string                     `json:"stop_reason,omitempty"`
	Replay         *ReplayCounts              `json:"replay,omitempty"`
	Remote         []RemoteObservation        `json:"remote_tasks,omitempty"`
	Dimensions     []Dimension                `json:"dimensions"`
	Evidence       []EvidenceResult           `json:"evidence"`
}

// Repository supplies work under original evaluation identities and publishes it atomically.
type Repository interface {
	PendingEvaluations(context.Context, int) ([]string, error)
	Begin(context.Context, string, int) (Job, bool, error)
	FindEvidence(context.Context, string, string) (Evidence, error)
	Publish(context.Context, Job, Result) error
	RecordFailure(context.Context, string, string, int) error
}

// EvidenceReader protects an artifact version while verifying its body.
type EvidenceReader interface {
	Open(context.Context, contract.Ref) (io.ReadCloser, error)
}

// Worker is independent of Runtime and the execution slot. It only reads original
// inputs and writes the evaluation and report data.
type Worker struct {
	Repository Repository
	Artifacts  EvidenceReader
	OnError    func(error)
	active     sync.Map // evaluation IDs claimed by the current process worker
}

// Run reconciles pending evaluations on startup and on a bounded polling interval.
func (w *Worker) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		err := w.Sweep(ctx)
		if err != nil && ctx.Err() == nil && w.OnError != nil {
			w.OnError(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Sweep processes a bounded set of committed evaluations.
func (w *Worker) Sweep(ctx context.Context) error {
	if w.Repository == nil || w.Artifacts == nil {
		return errors.New("evaluation worker requires storage and artifact reader")
	}
	lookup, closeLookup := context.WithTimeout(ctx, 10*time.Second)
	ids, err := w.Repository.PendingEvaluations(lookup, 10)
	closeLookup()
	if err != nil {
		return err
	}
	var failures []error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		job, closeJob := context.WithTimeout(ctx, 10*time.Second)
		err := w.process(job, id)
		closeJob()
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (w *Worker) process(ctx context.Context, id string) error {
	if _, busy := w.active.LoadOrStore(id, struct{}{}); busy {
		return nil
	}
	defer w.active.Delete(id)
	if err := ctx.Err(); err != nil {
		return err
	}
	job, eligible, err := w.Repository.Begin(ctx, id, MaxAttempts)
	if err != nil || !eligible {
		return err
	}
	result, err := w.compute(ctx, job)
	if err != nil {
		return w.recordAttemptFailure(ctx, id, "evaluation_input_unavailable", err)
	}
	if err := w.Repository.Publish(ctx, job, result); err != nil {
		// The write may have committed. RecordFailure only updates a
		// still-running evaluation and cannot overwrite its report.
		return w.recordAttemptFailure(ctx, id, "evaluation_publication_failed", err)
	}
	return nil
}

func (w *Worker) recordAttemptFailure(ctx context.Context, id, code string, err error) error {
	// A timed-out attempt must not also cancel the bounded failure write.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	updateErr := w.Repository.RecordFailure(save, id, code, MaxAttempts)
	return errors.Join(err, updateErr)
}

func (w *Worker) compute(ctx context.Context, job Job) (Result, error) {
	if job.Rule != MinimumFlowsRule && job.Rule != RequiredRecordsRule && job.Rule != HTTPTaskRule && job.Rule != RecordingRule && job.Rule != LoadRule && job.Rule != TrafficRule && job.Rule != HarnessRule && job.Rule != ComparisonRule && job.Rule != GenerationRule {
		return Result{}, errors.New("unknown persisted evaluation rule")
	}
	var result Result
	if err := json.Unmarshal(job.FixedInputs, &result); err != nil {
		return Result{}, fmt.Errorf("decode evaluation input: %w", err)
	}
	if result.RunStatus != "completed" && result.RunStatus != "failed" && result.RunStatus != "cancelled" {
		return Result{}, errors.New("recording evaluation input lacks terminal run status")
	}
	if (result.ThroughSeq > 0 || result.Pinned != nil) && len(result.Pinned) != len(job.EvidenceIDs) {
		return Result{}, errors.New("incomplete evaluation evidence snapshot")
	}
	result.Evidence = make([]EvidenceResult, 0, len(job.EvidenceIDs))
	for i, id := range job.EvidenceIDs {
		var evidence Evidence
		if result.Pinned != nil {
			if result.Pinned[i].ID != id || !result.Pinned[i].ValidSnapshot() {
				return Result{}, errors.New("evaluation evidence snapshot mismatch")
			}
			pinned := result.Pinned[i]
			if pinned.Status != "available" {
				result.Evidence = append(result.Evidence, pinned)
				continue
			}
			evidence = pinned.Evidence
		}
		if result.ThroughSeq == 0 {
			// For a first report only verify the association; never follow a replacement.
			indexed, err := w.Repository.FindEvidence(ctx, job.RunID, id)
			if err != nil && !errors.Is(err, artifact.ErrNotIndexed) {
				return Result{}, err
			}
			if result.Pinned == nil {
				evidence = indexed
				if err != nil {
					evidence = Evidence{ID: id}
				}
			}
			if err != nil || indexed != evidence || evidence.ID != id || !evidence.File.Valid() {
				result.Evidence = append(result.Evidence, EvidenceResult{Evidence: evidence, Status: "missing"})
				continue
			}
		}
		reader, err := w.Artifacts.Open(ctx, evidence.File)
		status := "verified"
		switch {
		case errors.Is(err, artifact.ErrPastRetention):
			status = "expired"
		case errors.Is(err, artifact.ErrBodyMissing), errors.Is(err, artifact.ErrNotIndexed):
			status = "missing"
		case errors.Is(err, artifact.ErrIntegrity):
			status = "corrupt"
		case errors.Is(err, artifact.ErrUnavailable):
			status = "unavailable"
			if state, ok := artifact.UnavailableState(err); ok {
				status = string(state)
			}
		case err != nil:
			return Result{}, err
		default:
			if err := reader.Close(); err != nil {
				return Result{}, err
			}
		}
		result.Evidence = append(result.Evidence, EvidenceResult{Evidence: evidence, Status: status})
	}
	execution := Dimension{Name: "execution", Status: "failed", Reason: result.Reason}
	if result.RunStatus == "completed" {
		execution.Status = "passed"
	}
	if result.RunStatus == "cancelled" {
		execution.Status = "cancelled"
	}
	effect := Dimension{Name: "effect", Status: "unverified", Reason: "capture_evidence_unavailable"}
	evidence := Dimension{Name: "evidence", Status: "unverified", Reason: "capture_evidence_unavailable"}
	allVerified := len(result.Evidence) > 0
	for _, item := range result.Evidence {
		allVerified = allVerified && item.Status == "verified"
	}
	// FlowCount aggregates all recordings. One readable file cannot verify the total.
	if allVerified {
		evidence.Status, evidence.Reason = "passed", ""
		if job.Rule == MinimumFlowsRule {
			if result.MinimumFlows == nil || *result.MinimumFlows < 1 {
				return Result{}, errors.New("missing frozen flow threshold")
			}
			effect.Status, effect.Reason = "failed", "minimum_flows_not_met"
			if result.FlowCount >= *result.MinimumFlows {
				effect.Status, effect.Reason = "passed", "minimum_flows_met"
			}
		} else if result.FlowCount > 0 {
			effect.Status, effect.Reason = "passed", ""
		}
	}
	if len(job.EvidenceIDs) == 0 {
		evidence.Reason, effect.Reason = "no_capture_evidence", "no_capture_evidence"
	}
	cleanupReason := "recording_terminal_cleanup_confirmed"
	if job.Rule == LoadRule {
		cleanupReason = "load_terminal_cleanup_confirmed"
		effect.Status, effect.Reason = "unverified", "load_target_not_assessed"
		evidence.Status, evidence.Reason = "unverified", "load_summary_unavailable"
		if allVerified && (len(result.Generation) == 0 || result.hasDatasetEvidence(true)) {
			evidence.Status, evidence.Reason = "passed", "load_summary_verified"
		}
	}
	if job.Rule == TrafficRule {
		if result.Replay == nil {
			return Result{}, errors.New("traffic evaluation input lacks replay counters")
		}
		cleanupReason = "traffic_terminal_cleanup_confirmed"
		effect.Status, effect.Reason = "unverified", "replay_evidence_unavailable"
		evidence.Status, evidence.Reason = "unverified", "traffic_evidence_unavailable"
		if allVerified {
			evidence.Status, evidence.Reason = "passed", ""
			switch {
			case result.Replay.Mismatched > 0:
				effect.Status, effect.Reason = "failed", "replayed_http_status_changed"
			case result.RunStatus == "completed" && result.Replay.Matched > 0 && result.Replay.Unknown == 0 && result.Replay.NotSent == 0 && result.Replay.MissingSteps == 0:
				effect.Status, effect.Reason = "passed", ""
			default:
				effect.Reason = "replay_incomplete"
			}
		}
	}
	if job.Rule == GenerationRule {
		cleanupReason = "generation_terminal_cleanup_confirmed"
		evidence.Status, evidence.Reason = "unverified", "generation_evidence_unavailable"
		effect.Status, effect.Reason = "unverified", "generation_evidence_unavailable"
		if allVerified && result.hasDatasetEvidence(false) {
			evidence.Status, evidence.Reason = "passed", "generated_dataset_verified"
			if slices.ContainsFunc(result.Generation, func(g GenerationSummary) bool { return g.Verified < g.Requested }) {
				effect.Status, effect.Reason = "failed", "generation_count_incomplete"
			} else if result.RunStatus == "completed" {
				effect.Status, effect.Reason = "passed", "generation_count_met"
			}
		}
	}
	if job.Rule == ComparisonRule {
		cleanupReason = "comparison_terminal_cleanup_confirmed"
		evidence.Status, evidence.Reason = "unverified", "comparison_evidence_unavailable"
		effect.Status, effect.Reason = "unverified", "comparison_evidence_unavailable"
		if allVerified && result.hasSampleChainEvidence() {
			evidence.Status, evidence.Reason = "passed", "comparison_artifact_verified"
			c := result.DataComparison
			switch {
			case c.Missing > 0 || c.Extra > 0 || c.FieldDifferenceKeys > 0 || c.LeftDuplicates > 0 || c.RightDuplicates > 0:
				effect.Status, effect.Reason = "failed", "dataset_differences_found"
			case c.Pending > 0 || c.LeftInvalid > 0 || c.RightInvalid > 0 || c.FieldCompared == 0 || (result.RunStatus != "completed" && result.Reason != "generated_partial"):
				effect.Reason = "dataset_comparison_incomplete"
			default:
				effect.Status, effect.Reason = "passed", "compared_datasets_match"
			}
		}
		if result.hasVerifiedReplayMismatch() {
			effect.Status, effect.Reason = "failed", "replayed_http_status_changed"
		}
	}
	if job.Rule == HarnessRule || job.Rule == RequiredRecordsRule {
		cleanupReason = "harness_terminal_cleanup_confirmed"
		effect.Status, effect.Reason = "unverified", "harness_check_result_not_assessed"
		evidence.Status, evidence.Reason = "unverified", "no_confirmed_harness_task_state"
		if len(result.Remote) != 0 {
			evidence.Status, evidence.Reason = "passed", "original_harness_task_state_verified"
		}
	}
	if job.Rule == HTTPTaskRule {
		cleanupReason = "task_terminal_cleanup_confirmed"
		effect.Status, effect.Reason = "unverified", "task_result_not_assessed"
		evidence.Status, evidence.Reason = "unverified", "no_confirmed_task_state"
		if len(result.Remote) > 0 {
			evidence.Status, evidence.Reason = "passed", "original_task_state_verified"
		}
	}
	var additional []Dimension
	if len(result.Assertions) > 0 {
		verdict, coverage := result.evaluateRecords()
		if job.Rule == HTTPTaskRule || job.Rule == HarnessRule || job.Rule == RequiredRecordsRule {
			effect, evidence = verdict, coverage
		} else {
			verdict.Name, coverage.Name = "agent_effect", "agent_evidence"
			additional = []Dimension{verdict, coverage}
		}
	}
	result.evaluateComparisons()
	business := Dimension{Name: "business", Status: "not_applicable"}
	if job.Rule == TrafficRule || job.Rule == ComparisonRule {
		business.Status, business.Reason = "unverified", "business_evidence_unavailable"
	}
	recovery := Dimension{Name: "recovery", Status: "not_applicable"}
	if job.Rule == LoadRule && result.Intervention != nil {
		var coverage, reset Dimension
		effect, recovery, coverage, reset = result.Intervention.dimensions()
		business = Dimension{Name: "business", Status: "unverified", Reason: "business_evidence_unavailable"}
		additional = append(additional, coverage, reset)
	}
	result.Dimensions = []Dimension{
		execution, effect, evidence,
		{Name: "cleanup", Status: "passed", Reason: cleanupReason},
		business,
		{Name: "hypothesis", Status: "not_applicable"},
		recovery,
	}
	result.Dimensions = append(result.Dimensions, additional...)
	return result, nil
}

// A script batch produces one file per generator and, for a load, one
// separate summary. A generator file alone cannot verify the load.
func (r Result) hasDatasetEvidence(withLoad bool) bool {
	if len(r.Generation) == 0 {
		return false
	}
	if !withLoad && len(r.Generation) == 1 && len(r.Evidence) == 1 && r.Evidence[0].StepKey == "" {
		return true // Legacy single-file reports did not pin the step.
	}
	unmatched := make(map[string]bool, len(r.Evidence))
	for _, e := range r.Evidence {
		if e.StepKey == "" || unmatched[e.StepKey] {
			return false
		}
		unmatched[e.StepKey] = true
	}
	for _, g := range r.Generation {
		if !unmatched[g.Step] {
			return false
		}
		delete(unmatched, g.Step)
	}
	return withLoad && len(unmatched) == 1 || !withLoad && len(unmatched) == 0
}
