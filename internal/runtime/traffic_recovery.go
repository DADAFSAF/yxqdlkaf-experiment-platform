package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// TrafficRecoveryStore reads unresolved steps and records confirmed closure.
type TrafficRecoveryStore interface {
	UnfinishedTrafficSteps(context.Context, string) (map[string]bool, error)
	CompleteTrafficStep(context.Context, persistence.TrafficCompletion) error
	CompleteTrafficRun(context.Context, string, bool, time.Time) error
}

// TrafficRecovery reconciles original operations at startup.
// It runs with admission closed and has no path that issues a start.
type TrafficRecovery struct {
	Plans               PlanSource
	Store               TrafficRecoveryStore
	Lifecycle           *artifact.Lifecycle
	Dispatch            RecordedDispatch
	ReleaseOriginal     func(contract.RecoveryAttempt) error
	CleanOriginal       func(contract.RecoveryAttempt) error
	GeneratorCollector  provider.GeneratorCollector
	ComparisonCollector provider.ComparisonCollector
	LoadCollector       provider.K6Collector
	Resets              *ResetStage
}

// Sweep applies confirmed facts and preserves isolation for unresolved Runs.
func (r TrafficRecovery) Sweep(ctx context.Context, pending []contract.RecoveryRun) error {
	var failures []error
	for _, run := range pending {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		if err := r.recoverRun(ctx, run); err != nil {
			failures = append(failures, fmt.Errorf("recover Run %s: %w", run.RunID, err))
		}
	}
	return errors.Join(failures...)
}

// WatchKnownHarness resumes read-only reconciliation after startup. Runs with
// unresolved local effects stay with the ordinary recovery path.
func (r TrafficRecovery) WatchKnownHarness(ctx context.Context, pending []contract.RecoveryRun, reader RecoveryReader, gate *AdmissionGate) {
	delay := 2 * time.Second
	for {
		var eligible []contract.RecoveryRun
		for _, run := range pending {
			if knownHarnessRecovery(run) {
				eligible = append(eligible, run)
			}
		}
		if len(eligible) == 0 {
			return
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(delay*2, 30*time.Second)
		check, cancel := context.WithTimeout(ctx, 10*time.Second)
		_ = r.Sweep(check, eligible)
		cancel()
		verify, cancel := context.WithTimeout(ctx, 5*time.Second)
		current, err := gate.Refresh(verify, reader)
		cancel()
		if err == nil {
			pending = current
		}
	}
}

func knownHarnessRecovery(run contract.RecoveryRun) bool {
	if run.OpenRecoveryCase || run.UnreleasedResources || !run.TerminalIncomplete || run.Status != "accepted" && run.Status != "running" {
		return false
	}
	known := false
	for _, attempt := range run.Attempts {
		if confirmedNonDelivery(attempt) {
			continue
		}
		if !recordedHandle(attempt) {
			return false
		}
		if attempt.Executor == (contract.Ref{ID: capability.HarnessExecutor, Version: "v1"}) {
			known = true
		} else if !attempt.Reclaimed {
			return false
		}
	}
	return known
}

func (r TrafficRecovery) recoverRun(ctx context.Context, run contract.RecoveryRun) error {
	if run.Status == "needs_review" && run.TerminalIncomplete && !run.OpenRecoveryCase {
		// A failed terminal write can move a fully reclaimed data job to review.
		// Only re-read its publications. Never stop or restart a live job here.
		if reviewedDataRun(run) || hasMiddlewareAttempt(run) {
			return r.recoverIsolated(ctx, run, "")
		}
		for _, a := range run.Attempts {
			if a.OperationType == "reset" {
				return r.recoverIsolated(ctx, run, a.OperationID)
			}
		}
	}
	if run.OpenRecoveryCase || !run.TerminalIncomplete || run.Status != "accepted" && run.Status != "running" {
		return nil
	}
	return r.recoverIsolated(ctx, run, "")
}

// Manual review may inspect one Harness task or release one reclaimed local group.
// Only the startup sweep may stop a native process.
func (r TrafficRecovery) recoverIsolated(ctx context.Context, run contract.RecoveryRun, reviewOperation string) error {
	plan, err := r.Plans.Find(ctx, run.PlanID)
	if err != nil {
		return err
	}
	if len(plan.Execution.Steps) > 0 && plan.Execution.Steps[0].Binding.ProviderImplementation.ID == contract.MiddlewareProvider {
		return r.recoverMiddleware(ctx, run, plan, reviewOperation)
	}
	if run.Status == "needs_review" && reviewOperation == "" && reviewedDataRun(run) {
		for _, s := range plan.Execution.Steps {
			if s.Capability != capability.GeneratorRef && s.Capability != capability.ComparisonRef {
				return persistence.ErrReceiptConflict
			}
		}
	}
	hasReplay := false
	for _, step := range plan.Execution.Steps {
		switch step.Capability {
		case contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}:
			hasReplay = true
		case contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}, capability.HTTPLoadRef:
		case capability.HarnessTaskRef, capability.NetworkLatencyRef, capability.ComparisonRef, capability.GeneratorRef:
		default:
			return nil
		}
	}
	pending, err := r.Store.UnfinishedTrafficSteps(ctx, run.RunID)
	if err != nil {
		return err
	}
	attempts := make(map[string]contract.RecoveryAttempt, len(run.Attempts))
	var mount *contract.RecoveryAttempt
	for _, a := range run.Attempts {
		if a.OperationType == "check_mount" {
			if mount != nil || a.IdentityConflict {
				return persistence.ErrReceiptConflict
			}
			mount = &a
		}
	}
	for _, attempt := range run.Attempts {
		if attempt.OperationType == "check_mount" {
			continue
		}
		if attempt.OperationType == "reset" {
			if attempt.IdentityConflict || plan.Execution.Reset == nil || attempt.StepKey != plan.Execution.Reset.Request.Step {
				return persistence.ErrReceiptConflict
			}
			if err := r.Resets.confirm(ctx, run.RunID, attempt.AttemptID, attempt.OperationID, contract.Ref{}); err != nil {
				return err
			}
			if r.Resets.Handoff != nil && recordedHandle(attempt) {
				if err := r.Resets.Handoff.inspect(ctx, plan, attempt, false); err != nil {
					return errors.Join(persistence.ErrResetPending, err)
				}
				if mount != nil && recordedHandle(*mount) {
					if err := r.Resets.Handoff.inspect(ctx, plan, *mount, false); err != nil {
						return errors.Join(persistence.ErrResetPending, err)
					}
					if run.Status == "running" || run.Status == "accepted" {
						return r.Resets.finish(ctx, run.RunID, plan)
					}
				}
			}
			return persistence.ErrResetPending
		}
		if _, repeated := attempts[attempt.StepKey]; repeated {
			return errors.New("traffic recovery requires one original attempt per step")
		}
		attempts[attempt.StepKey] = attempt
	}
	if mount != nil {
		return persistence.ErrReceiptConflict
	}
	var failures []error
	for _, step := range plan.Execution.Steps {
		if !pending[step.ID] {
			continue
		}
		result := persistence.TrafficCompletion{RunID: run.RunID, StepKey: step.ID, FailureCode: "recovery_not_dispatched"}
		if attempt, exists := attempts[step.ID]; exists {
			if reviewOperation != "" && !reviewableAttempt(attempt, reviewOperation) {
				// Leave the step pending so it still prevents terminal release.
				continue
			}
			result.AttemptID = attempt.AttemptID
			var recoveryErr error
			if step.Capability == capability.NetworkLatencyRef && !confirmedNonDelivery(attempt) {
				recoveryErr = r.recoverLatency(ctx, step, attempt, &result)
			} else if (step.Capability == capability.GeneratorRef || step.Capability == capability.ComparisonRef) && attempt.Reclaimed {
				recoveryErr = r.recoverData(ctx, attempt, step, &result, run.Status == "needs_review")
			} else if step.Capability == capability.HTTPLoadRef && attempt.Reclaimed {
				// The original group is needed to prove ownership and writer exit
				// when the controller stopped before publication.
				result.FailureCode = "recovery_result_unconfirmed"
				recoveryErr = r.recoverLoadSummary(ctx, attempt, step, &result)
				if recoveryErr == nil {
					recoveryErr = r.releaseOriginal(attempt)
				}
			} else {
				recoveryErr = r.recoverAttempt(ctx, attempt, &result)
			}
			if recoveryErr != nil {
				failures = append(failures, fmt.Errorf("step %s: %w", step.ID, recoveryErr))
				continue
			}
		}
		// A terminal query proves the remote outcome, but cannot restore
		// continuous observations across a controller restart. Keep any
		// earlier failure and leave committed steps untouched.
		if result.Remote != nil && result.FailureCode == "" {
			for _, dep := range step.Dependencies {
				if dep.Gate == scenario.WhileRunning {
					result.FailureCode = "dependency_unconfirmed"
					break
				}
			}
		}
		result.FinishedAt = time.Now()
		if err := r.Store.CompleteTrafficStep(ctx, result); err != nil {
			failures = append(failures, err)
			continue
		}
		if a, ok := attempts[step.ID]; ok && r.CleanOriginal != nil && recordedHandle(a) && a.Executor == (contract.Ref{ID: capability.NativeExecutor, Version: "v1"}) && result.Output.Valid() {
			if err := r.CleanOriginal(a); err != nil {
				slog.Warn("retained recovered workspace after step commit", "attempt", a.AttemptID, "error", err)
			}
		}
		delete(pending, step.ID)
	}
	if len(pending) != 0 || run.UnreleasedResources {
		return errors.Join(failures...)
	}
	return r.Store.CompleteTrafficRun(ctx, run.RunID, hasReplay, time.Now())
}

// A restart loses continuous coverage. Reconstruct only the original cleanup
// address from the frozen plan and attempt, including when POST lost its reply.
func (r TrafficRecovery) recoverLatency(ctx context.Context, step planner.ExecutionStep, a contract.RecoveryAttempt, result *persistence.TrafficCompletion) error {
	if a.IdentityConflict || !a.StartRecorded || a.NotDispatched || step.Binding.ContractDigest != a.BindingDigest ||
		step.Binding.ProviderImplementation != a.Provider || step.Binding.ExecutorImplementation != a.Executor {
		return ErrProxyRemovalPending
	}
	op := contract.OperationIntent{RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID, OperationID: a.OperationID,
		Provider: a.Provider, Executor: a.Executor, BindingDigest: a.BindingDigest, Binding: a.Binding, Payload: step.Intent,
		Action: contract.ActionStart, ExternalKey: a.Handle}
	if err := BindLatencyRule(&op); err != nil {
		return err
	}
	budget := time.Duration(step.Limits["control_budget_ms"]) * time.Millisecond
	removed, err := r.Dispatch.RemoveLatency(ctx, op, time.Now().Add(budget))
	if err != nil {
		return err
	}
	result.Latency = &persistence.LatencyEvidence{RemovedAt: removed}
	result.FailureCode = "recovery_load_unverified"
	return nil
}

// Only confirmed non-delivery is bookkeeping. A reclaimed process can still
// require a cgroup removal, which must stay scoped to the selected operation.
func confirmedNonDelivery(a contract.RecoveryAttempt) bool {
	return !a.IdentityConflict && a.Handle == "" && !a.Reclaimed && (!a.StartRecorded || a.NotDispatched)
}

func recordedHandle(a contract.RecoveryAttempt) bool {
	return !a.IdentityConflict && a.Handle != "" && a.OperationID != "" && a.StartRecorded && !a.NotDispatched
}

func reviewableAttempt(a contract.RecoveryAttempt, operation string) bool {
	if confirmedNonDelivery(a) {
		return true
	}
	if a.OperationID != operation || !recordedHandle(a) {
		return false
	}
	return a.Executor == (contract.Ref{ID: capability.HarnessExecutor, Version: "v1"}) ||
		a.Reclaimed && a.Executor == (contract.Ref{ID: capability.NativeExecutor, Version: "v1"})
}

func (r TrafficRecovery) recoverAttempt(ctx context.Context, attempt contract.RecoveryAttempt, result *persistence.TrafficCompletion) error {
	if confirmedNonDelivery(attempt) {
		return nil
	}
	if !recordedHandle(attempt) {
		return errors.New("original handle and start records do not establish delivery")
	}
	if attempt.Executor == (contract.Ref{ID: capability.HarnessExecutor, Version: "v1"}) {
		return r.observeOriginalHarness(ctx, attempt, result)
	}
	if attempt.Reclaimed {
		result.FailureCode = "recovery_result_unconfirmed"
		return r.releaseOriginal(attempt)
	}
	if attempt.Executor != (contract.Ref{ID: capability.NativeExecutor, Version: "v1"}) {
		return errors.New("original execution state requires further verification")
	}
	deadline := time.Now().Add(4 * time.Second)
	control, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	reply, err := r.Dispatch.Control(control, contract.ControlCall{
		RequestID: recordingID(), RunID: attempt.RunID, StepKey: attempt.StepKey, AttemptID: attempt.AttemptID,
		OperationID: attempt.OperationID, Action: contract.ActionStop, Provider: attempt.Provider, Executor: attempt.Executor,
		BindingDigest: attempt.BindingDigest, Binding: attempt.Binding, Handle: attempt.Handle, Deadline: deadline,
	})
	if !reply.Stored && reply.Fact.ResultID != "" {
		reply, err = r.Dispatch.RetryReceipt(ctx, reply)
	}
	if err != nil || !reply.Stored || reply.Fact.Snapshot == nil || !reply.Fact.Snapshot.Reclaimed {
		return errors.Join(errors.New("original process cleanup remains unconfirmed"), err)
	}
	attempt.Reclaimed = true // The stop snapshot was durably confirmed above.
	result.FailureCode = "recovery_result_unconfirmed"
	return r.releaseOriginal(attempt)
}

func (r TrafficRecovery) observeOriginalHarness(ctx context.Context, attempt contract.RecoveryAttempt, result *persistence.TrafficCompletion) error {
	read, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	deadline, _ := read.Deadline()
	reply, err := r.Dispatch.Control(read, contract.ControlCall{RequestID: recordingID(), RunID: attempt.RunID,
		StepKey: attempt.StepKey, AttemptID: attempt.AttemptID, OperationID: attempt.OperationID, Action: contract.ActionInspect,
		Provider: attempt.Provider, Executor: attempt.Executor, BindingDigest: attempt.BindingDigest, Binding: attempt.Binding,
		Handle: attempt.Handle, Deadline: deadline})
	if !reply.Stored && reply.Fact.ResultID != "" {
		reply, err = r.Dispatch.RetryReceipt(ctx, reply)
	}
	if err != nil || !reply.Stored || reply.Fact.Snapshot == nil || !reply.Fact.Snapshot.Reclaimed {
		return errors.Join(errors.New("original Harness operation still requires verification"), err)
	}
	applyHarnessObservation(result, attempt.Handle, reply.Fact.Snapshot, attempt.WaitFailure)
	return nil
}

func (r TrafficRecovery) releaseOriginal(attempt contract.RecoveryAttempt) error {
	if r.ReleaseOriginal == nil || attempt.Handle == "" || attempt.Executor != (contract.Ref{ID: capability.NativeExecutor, Version: "v1"}) {
		return errors.New("original native release cannot be verified")
	}
	return r.ReleaseOriginal(attempt)
}
