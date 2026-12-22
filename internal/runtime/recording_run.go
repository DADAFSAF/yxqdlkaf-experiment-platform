package runtime

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

// ErrUnsupportedPlan means this execution assembly cannot run the frozen plan.
var ErrUnsupportedPlan = errors.New("plan is outside the registered HTTP traffic execution contract")

// ErrSubmissionGeneration means the restored database cannot confirm an old key.
var ErrSubmissionGeneration = errors.New("submission generation changed")

// ErrPlanGeneration requires a fresh preview for a current-generation key.
var ErrPlanGeneration = errors.New("plan generation changed")

// TrafficStore contains the durable Runtime operations used by HTTP traffic runs.
type TrafficStore interface {
	IntentStore
	ResolveAdmission(context.Context, persistence.Admission, string) (persistence.AcceptedRun, error)
	ExecutionLedger
	FindAccepted(context.Context, string, persistence.Submission) (persistence.AcceptedRun, error)
	Accept(context.Context, persistence.Admission) (persistence.AcceptedRun, error)
	RecordStepReady(context.Context, contract.ReceiptFact) error
	RecordStepWindow(context.Context, string, string, persistence.StepWindow) error
	MarkTrafficStepStarted(context.Context, contract.OperationIntent) error
	CompleteTrafficStep(context.Context, persistence.TrafficCompletion) error
	CompleteTrafficRun(context.Context, string, bool, time.Time) error
	FindCancellation(context.Context, string, string, persistence.Cancellation) (persistence.CancelResult, error)
	RequestCancellation(context.Context, string, string, string, persistence.Cancellation, bool) (persistence.CancelResult, error)
}

// PlanSource loads the exact persisted plan for admission.
type PlanSource interface {
	Find(context.Context, string) (planner.Snapshot, error)
}

// TrafficRuntime provides the single HTTP traffic execution lane. Its parent
// context owns workers independently of the HTTP submission context.
type TrafficRuntime struct {
	Parent              context.Context
	Gate                *AdmissionGate
	Store               TrafficStore
	Plans               PlanSource
	Lifecycle           *artifact.Lifecycle
	Dispatch            RecordedDispatch
	Collector           provider.RecordingCollector
	ReplayCollector     provider.ReplayCollector
	ComparisonCollector provider.ComparisonCollector
	GeneratorCollector  provider.GeneratorCollector
	LoadCollector       provider.K6Collector
	Generation          string
	DeploymentPaused    func() (bool, error)
	CheckPlan           func(context.Context, planner.Snapshot) error
	ReportError         func(error)
	Reviews             *ReviewWorker
	Resets              *ResetStage

	submitMu sync.Mutex
	pending  *pendingAdmission
	mu       sync.Mutex
	workers  sync.WaitGroup
	closed   bool
	active   *trafficRunControl
}

// Submit finds an earlier acceptance before checking the current generation.
// A newly accepted Run starts at most one worker while owning the pipeline slot.
func (r *TrafficRuntime) Submit(ctx context.Context, key string, request persistence.Submission) (persistence.AcceptedRun, error) {
	prefix, suffix, ok := strings.Cut(key, ":")
	if !ok || prefix == "" || suffix == "" || len(key) > 256 || request.PlanID == "" || request.PlanDigest == "" {
		return persistence.AcceptedRun{}, ErrUnsupportedPlan
	}
	r.submitMu.Lock()
	defer r.submitMu.Unlock()
	accepted, err := r.Store.FindAccepted(ctx, key, request)
	if !errors.Is(err, sql.ErrNoRows) {
		return accepted, err
	}
	if prefix != r.Generation {
		return persistence.AcceptedRun{}, ErrSubmissionGeneration
	}
	plan, err := r.Plans.Find(ctx, request.PlanID)
	if err == nil && plan.Generation != r.Generation {
		return persistence.AcceptedRun{}, ErrPlanGeneration
	}
	r.mu.Lock()
	closed, pending := r.closed || r.Parent.Err() != nil, r.pending != nil
	r.mu.Unlock()
	if pending {
		return persistence.AcceptedRun{}, ErrRecoveryPending
	}
	if closed || r.deploymentPaused() {
		return persistence.AcceptedRun{}, ErrIntakePaused
	}
	if err != nil {
		return persistence.AcceptedRun{}, err
	}
	if plan.Digest != request.PlanDigest {
		return persistence.AcceptedRun{}, persistence.ErrPlanReferenceMismatch
	}
	if request.RetryOf != "" {
		sourceStore, ok := r.Store.(interface {
			RetrySource(context.Context, string, string) (planner.Snapshot, error)
		})
		if !ok {
			return persistence.AcceptedRun{}, ErrUnsupportedPlan
		}
		original, err := sourceStore.RetrySource(ctx, request.RetryOf, "")
		if err != nil {
			return persistence.AcceptedRun{}, err
		}
		if err := persistence.MatchRetry(original, plan); err != nil {
			return persistence.AcceptedRun{}, err
		}
	}
	if err := r.CheckPlan(ctx, plan); err != nil {
		return persistence.AcceptedRun{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Read deployment state again after preflight under the same lock used
	// to confirm a pause. Keep it through slot acquisition and commit resolution.
	if r.closed || r.Parent.Err() != nil || r.deploymentPaused() {
		return persistence.AcceptedRun{}, ErrIntakePaused
	}
	runID := recordingID()
	slot, err := r.Gate.Acquire(runID)
	if err != nil {
		return persistence.AcceptedRun{}, err
	}
	admission := persistence.Admission{Submission: request, RunID: runID, RequestID: recordingID(), Source: "api",
		IdempotencyKey: key, PlanGeneration: r.Generation, AcceptedAt: time.Now(), ArtifactRetention: persistence.DefaultUploadRetention}
	accepted, err = r.Store.Accept(ctx, admission)
	if err != nil || accepted.RunID != runID {
		var unknown *persistence.UnconfirmedAdmission
		if errors.As(err, &unknown) {
			r.resolveLater(slot, admission, unknown.TransactionID, plan)
		} else if !errors.Is(err, persistence.ErrAdmissionCommitUnknown) {
			r.Gate.ReleaseConfirmed(slot)
		}
		return accepted, err
	}
	return r.startAccepted(slot, accepted, plan)
}

// startAccepted requires r.mu and the original slot. HTTP retries never enter here.
func (r *TrafficRuntime) startAccepted(slot *RunSlot, accepted persistence.AcceptedRun, plan planner.Snapshot) (persistence.AcceptedRun, error) {
	// The durable acceptance remains queryable if shutdown won the race
	// with commit. Only startup recovery may close this unstarted Run.
	if r.closed || r.Parent.Err() != nil {
		return accepted, nil
	}
	startGate, err := NewStartGate(accepted.RunID, accepted.Deadline, nil)
	if err != nil {
		r.Gate.Invalidate()
		return persistence.AcceptedRun{}, err
	}
	runCtx, stop := context.WithCancelCause(r.Parent)
	control := &trafficRunControl{gate: startGate, stop: stop}
	if accepted.StopRequested {
		control.applyCancellation(persistence.CancelResult{StopRequested: true, Status: accepted.Status})
	}
	r.active = control
	r.workers.Go(func() {
		defer stop(nil)
		defer control.gate.Close()
		err := r.runTraffic(runCtx, accepted, plan, control)
		r.mu.Lock()
		r.active = nil
		if err != nil {
			r.Gate.Invalidate()
			if r.Reviews != nil {
				mark, cancel := context.WithTimeout(r.Parent, 3*time.Second)
				if e := r.Reviews.Store.MarkReview(mark, accepted.RunID); e != nil {
					err = errors.Join(err, e)
				}
				cancel()
			}
		} else {
			r.Gate.ReleaseConfirmed(slot)
		}
		r.mu.Unlock()
		if err != nil {
			if r.ReportError != nil {
				r.ReportError(err)
			}
		}
	})
	return accepted, nil
}

// Shutdown stops new submissions and waits for current workers to finish or isolate their Run.
func (r *TrafficRuntime) Shutdown() {
	r.mu.Lock()
	r.closed = true
	if r.pending != nil {
		r.pending.cancel()
	}
	if r.active != nil {
		r.active.gate.Close()
	}
	r.mu.Unlock()
	r.workers.Wait()
}

func (r *TrafficRuntime) runTraffic(ctx context.Context, run persistence.AcceptedRun, plan planner.Snapshot, control *trafficRunControl) error {
	if err := r.scheduleSteps(ctx, run, plan.Execution, control); err != nil {
		return err
	}
	hasReplay := false
	for _, step := range plan.Execution.Steps {
		hasReplay = hasReplay || step.Capability.ID == capability.HTTPReplayID
	}
	if err := r.reconcileStorage(control, nil); err != nil {
		return err
	}
	control.mu.Lock()
	if control.unconfirmed {
		control.mu.Unlock()
		return ErrCancellationUnconfirmed
	}
	if p := plan.Execution.Reset; p != nil {
		control.mu.Unlock()
		// Cleanup has its own deadline and stops with the service. Never hold
		// the ordinary launch lock during site verification or a network call.
		budget := time.Duration(p.ResetBudgetMS) * time.Millisecond
		budget += min(time.Duration(p.CheckBudgetMS)*time.Millisecond, math.MaxInt64-budget)
		cleanup, cancel := context.WithTimeout(r.Parent, budget)
		defer cancel()
		if err := r.Resets.Prepare(cleanup, run.RunID, plan); err != nil {
			return errors.Join(persistence.ErrResetPending, err)
		}
		return r.Resets.finish(cleanup, run.RunID, plan)
	}
	defer control.mu.Unlock()
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	finishedAt := time.Now()
	err := r.Store.CompleteTrafficRun(save, run.RunID, hasReplay, finishedAt)
	if errors.Is(err, persistence.ErrExecutionWriteUnknown) {
		err = r.Store.CompleteTrafficRun(save, run.RunID, hasReplay, finishedAt)
	}
	return err
}

func (r *TrafficRuntime) executeTrafficStep(ctx context.Context, run persistence.AcceptedRun, step planner.ExecutionStep, inputs map[string]contract.Ref, worker *stepResult, control *trafficRunControl, reservation *contract.ModelReservation, deadline time.Time) error {
	result := &worker.completion
	stepCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if err := stepCtx.Err(); err != nil {
		result.FailureCode, result.Skipped = resultErrorCode(err), true
		if errors.Is(context.Cause(ctx), errDependencyLost) {
			result.FailureCode = "dependency_lost"
		}
		return nil
	}
	binding, err := json.Marshal(step.Binding)
	if err != nil {
		return err
	}
	payload := step.Intent
	if step.Capability.ID == capability.HTTPReplayID {
		var replay capability.HTTPReplayIntent
		if err := json.Unmarshal(step.Intent, &replay); err != nil {
			return err
		}
		ref := inputs["sample"]
		replay.Sample = &ref
		payload, err = json.Marshal(replay)
		if err != nil {
			return err
		}
	}
	if step.Capability == capability.ComparisonRef {
		payload, err = bindComparisonIntent(step.Intent, inputs)
		if err != nil {
			return err
		}
	}
	intent := contract.OperationIntent{SlotGroup: control.overlap.groupFor(step.ID), ModelReservation: reservation, RunID: run.RunID, StepKey: step.ID, AttemptID: recordingID(), AttemptNo: 1, OperationID: recordingID(),
		Action: contract.ActionStart, Provider: step.Binding.ProviderImplementation, Executor: step.Binding.ExecutorImplementation,
		Binding: binding, BindingDigest: step.Binding.ContractDigest, Payload: payload, RecordedAt: time.Now(), Deadline: deadline}
	if intent.Provider.ID == contract.MiddlewareProvider {
		return r.executeMiddleware(stepCtx, intent, control, result)
	}
	if step.Capability == capability.HarnessTaskRef {
		intent.ExternalKey = intent.OperationID
	}
	if step.Capability == capability.NetworkLatencyRef {
		if err := BindLatencyRule(&intent); err != nil {
			return err
		}
	}
	handoff, err := PrepareIntent(stepCtx, r.Lifecycle, r.Store, intent, inputs)
	switch {
	case errors.Is(err, artifact.ErrNotIndexed), errors.Is(err, artifact.ErrPastRetention), errors.Is(err, artifact.ErrUnavailable),
		errors.Is(err, artifact.ErrBodyMissing), errors.Is(err, artifact.ErrIntegrity):
		result.FailureCode = "input_unavailable"
		return nil
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		result.FailureCode = resultErrorCode(err)
		if errors.Is(context.Cause(ctx), errDependencyLost) {
			result.FailureCode = "dependency_lost"
		}
		return nil
	case persistence.StorageInterrupted(err):
		control.mu.Lock()
		control.enterStorageOutage(time.Time{})
		control.mu.Unlock()
		result.FailureCode = "storage_outage"
		return nil
	case err != nil:
		return err
	}

	if step.Capability == capability.NetworkLatencyRef {
		return r.executeLatency(stepCtx, intent, handoff, control, step, result)
	}
	startCtx, finishStart := context.WithDeadline(r.Parent, deadline)
	started, persisted, err := r.start(startCtx, intent, handoff, control)
	finishStart()
	worker.process = started.Process
	if persisted {
		result.AttemptID = intent.AttemptID
	}
	if started.Stored && started.Fact.Delivery == contract.NotDispatched {
		cancelled, err := control.decision()
		if err != nil {
			return err
		}
		result.FailureCode = "step_not_dispatched"
		if errors.Is(context.Cause(ctx), errDependencyLost) {
			result.FailureCode = "dependency_lost"
		}
		if cancelled {
			result.FailureCode = "run_cancelled"
		}
		return nil
	}
	if err != nil {
		if started.Stored && started.Fact.Delivery == contract.Dispatched && started.Fact.StartHandle != "" && persistence.StorageInterrupted(err) {
			control.mu.Lock()
			control.enterStorageOutage(time.Time{})
			control.mu.Unlock()
			return r.collectExecutionStep(stepCtx, intent, started, step.Capability, result, control)
		}
		if !persisted && persistence.StorageInterrupted(err) {
			control.mu.Lock()
			control.enterStorageOutage(time.Time{})
			control.mu.Unlock()
			result.FailureCode = "storage_outage"
			return nil
		}
		if (errors.Is(err, ErrLaunchClosed) || errors.Is(err, ErrLaunchExpired)) && errors.Is(context.Cause(ctx), errDependencyLost) && started.Fact.ResultID == "" {
			result.FailureCode = "dependency_lost"
			return nil
		}
		if errors.Is(err, ErrLaunchClosed) && errors.Is(context.Cause(ctx), errTrafficStorageOutage) {
			result.FailureCode = "storage_outage"
			return nil
		}
		if errors.Is(err, ErrLaunchClosed) || !persisted && errors.Is(err, context.DeadlineExceeded) {
			cancelled, decisionErr := control.decision()
			if decisionErr == nil && cancelled {
				result.FailureCode = "run_cancelled"
				return nil
			}
		}
		return err
	}
	return r.collectExecutionStep(stepCtx, intent, started, step.Capability, result, control)
}

func (r *TrafficRuntime) collectExecutionStep(ctx context.Context, intent contract.OperationIntent, start DispatchOutcome, capabilityRef contract.Ref, result *persistence.TrafficCompletion, state *trafficRunControl) error {
	if capabilityRef == capability.HarnessTaskRef {
		return r.collectHarness(ctx, intent, start, result, state)
	}
	return r.collectTrafficStep(ctx, intent, start, capabilityRef.ID, result, state)
}
func (r *TrafficRuntime) collectTrafficStep(ctx context.Context, intent contract.OperationIntent, original DispatchOutcome, capabilityID string, result *persistence.TrafficCompletion, state *trafficRunControl) error {
	ref := executor.ProcessRef{RunID: intent.RunID, AttemptID: intent.AttemptID, OperationID: intent.OperationID, Handle: original.Fact.StartHandle}
	probe, stopProbe := context.WithCancel(ctx)
	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		r.watchTrafficStorage(probe, state)
	}()
	var waitErr error
	if original.Process == nil {
		waitErr = errors.New("native launch missing process session")
	} else if capabilityID == capability.HTTPLoadRef.ID {
		waitErr = r.waitLoad(ctx, original.Process, intent, original.Load, state)
	} else {
		waitErr = r.waitNative(ctx, original.Process, ref.Handle, intent, state)
	}
	stopProbe()
	<-probeDone
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	action := contract.ActionInspect
	if waitErr != nil {
		action = contract.ActionStop
	}
	control, err := r.finishTrafficProcess(cleanup, state, contract.ControlCall{
		RequestID: recordingID(), RunID: intent.RunID, StepKey: intent.StepKey, AttemptID: intent.AttemptID, OperationID: intent.OperationID,
		Action: action, Provider: intent.Provider, Executor: intent.Executor, BindingDigest: intent.BindingDigest, Binding: intent.Binding,
		Handle: ref.Handle, Deadline: time.Now().Add(trafficStopBudget)}, intent, original)
	if !control.Stored && control.Fact.ResultID != "" {
		control, err = r.Dispatch.RetryReceipt(cleanup, control)
	}
	if err != nil || !control.Stored || control.Fact.Snapshot == nil || !control.Fact.Snapshot.Reclaimed {
		return errors.Join(errors.New("original process cleanup remains unresolved"), err)
	}
	if original.Process == nil {
		return waitErr
	}
	state.mu.Lock()
	outage := state.outage != nil
	state.mu.Unlock()
	if outage {
		result.FailureCode = "storage_outage"
		return original.Process.ReleaseOutputs()
	}
	cancelledCapture := capabilityID == capability.HTTPRecordID && errors.Is(context.Cause(ctx), errRunCancelled)
	switch {
	case waitErr != nil && !cancelledCapture, control.Fact.Snapshot.ExitCode == nil, *control.Fact.Snapshot.ExitCode != 0:
		result.FailureCode = "recording_interrupted"
		if capabilityID == capability.GeneratorRef.ID {
			result.FailureCode = "generation_interrupted"
		} else if capabilityID == capability.ComparisonRef.ID {
			result.FailureCode = "comparison_interrupted"
		} else if capabilityID == capability.HTTPReplayID {
			result.FailureCode = "replay_outcome_unknown"
		} else if capabilityID == capability.HTTPLoadRef.ID {
			result.FailureCode = "load_interrupted"
			if errors.Is(waitErr, errLoadLimit) {
				result.FailureCode = "load_error_limit"
			}
			if errors.Is(waitErr, errLoadObservation) {
				result.FailureCode = "load_observation_failed"
			}
		}
	case capabilityID == capability.HTTPLoadRef.ID:
		return r.finishLoadSummary(cleanup, intent, ref, result, original.Process.ReleaseOutputs)
	case capabilityID == capability.GeneratorRef.ID:
		record, coverage, err := r.GeneratorCollector.Collect(cleanup, intent, ref)
		if errors.Is(err, provider.ErrInvalidGeneratedDataset) {
			result.FailureCode = "generated_dataset_invalid"
		} else if err != nil {
			return fmt.Errorf("original generated dataset remains unconfirmed: %w", err)
		} else {
			result.Output, result.Slot, result.Coverage = record.Ref, "dataset", &coverage
			if coverage.Verified < coverage.Requested {
				result.FailureCode = "generated_partial"
			}
		}
	case capabilityID == capability.ComparisonRef.ID:
		if err := r.collectComparison(cleanup, intent, ref, result); err != nil {
			return err
		}
	case capabilityID == capability.HTTPReplayID:
		if err := r.collectReplay(cleanup, intent, ref, result); err != nil {
			return err
		}
	default:
		collect := r.Collector.Collect
		if state.overlap.planned(intent.StepKey) {
			if !state.overlap.acknowledged {
				result.FailureCode = "normal_stop_not_confirmed"
				break
			}
			collect = r.Collector.CollectAfterStop
		}
		capture, err := collect(cleanup, intent, ref)
		if errors.Is(err, provider.ErrNoCompleteCapture) {
			result.FailureCode = "no_complete_capture"
		} else if errors.Is(err, artifact.ErrIntegrity) || errors.Is(err, provider.ErrInvalidCaptureOutput) {
			result.FailureCode = "capture_output_invalid"
		} else if err != nil {
			return fmt.Errorf("original capture remains unconfirmed: %w", err)
		} else {
			result.Output, result.Slot, result.FlowCount, result.StopReason = capture.Artifact.Ref, "capture", capture.FlowCount, capture.StopReason
		}
	}
	if cancelledCapture {
		result.FailureCode = "run_cancelled"
	}
	return original.Process.ReleaseOutputs()
}

func (r *TrafficRuntime) collectReplay(ctx context.Context, intent contract.OperationIntent, ref executor.ProcessRef, result *persistence.TrafficCompletion) error {
	output, summary, err := r.ReplayCollector.Collect(ctx, intent, ref)
	if errors.Is(err, provider.ErrInvalidReplayResult) {
		result.FailureCode = "replay_outcome_unknown"
		return nil
	}
	if err != nil {
		return fmt.Errorf("original replay result remains unconfirmed: %w", err)
	}
	result.Output, result.Slot = output.Ref, "result"
	result.Replay = &evaluation.ReplayCounts{}
	for _, row := range summary.Entries {
		switch {
		case row.State == "unknown":
			result.Replay.Unknown++
		case row.State == "not_sent":
			result.Replay.NotSent++
		case row.Status == row.ExpectedStatus:
			result.Replay.Matched++
		default:
			result.Replay.Mismatched++
		}
	}
	switch summary.Reason {
	case "invalid_sample":
		result.FailureCode = "invalid_replay_sample"
	case "request_outcome_unknown":
		result.FailureCode = "replay_outcome_unknown"
	}
	return nil
}

func (r *TrafficRuntime) start(ctx context.Context, intent contract.OperationIntent, handoff *IntentHandoff, control *trafficRunControl) (DispatchOutcome, bool, error) {
	if err := handoff.Persist(ctx); err != nil && !errors.Is(err, contract.ErrIntentCommitUnknown) {
		return DispatchOutcome{}, false, err
	}
	confirmed, err := handoff.Confirm(ctx)
	if err != nil {
		return DispatchOutcome{}, true, err
	}
	return r.launchConfirmed(ctx, intent, confirmed, control, time.Time{})
}
func (r *TrafficRuntime) launchConfirmed(ctx context.Context, intent contract.OperationIntent, confirmed ConfirmedIntent, control *trafficRunControl, expiry time.Time) (DispatchOutcome, bool, error) {
	gate := control.gate
	call, err := gate.AuthorizeReserved(confirmed, recordingID(), expiry, control.overlap.followerToken(intent.StepKey))
	if err != nil {
		return DispatchOutcome{}, true, err
	}
	defer gate.Withdraw(call.RequestID)
	if intent.SlotGroup != nil && intent.SlotGroup.Leader == intent.StepKey {
		control.overlap.remember(call, "")
	}
	outcome, err := r.Dispatch.Start(ctx, call)
	if intent.SlotGroup != nil && intent.SlotGroup.Leader == intent.StepKey {
		control.overlap.remember(call, outcome.Reservation)
	}
	if !outcome.Stored && outcome.Fact.ResultID != "" {
		storage, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		outcome, err = r.Dispatch.RetryReceipt(storage, outcome)
	}
	if intent.SlotGroup != nil && intent.SlotGroup.Leader == intent.StepKey && outcome.Fact.Delivery == contract.Dispatched && outcome.Reservation == "" {
		err = errors.Join(err, errors.New("missing original capture reservation"))
	}
	if err != nil || !outcome.Stored || outcome.Fact.Delivery != contract.Dispatched || outcome.Fact.StartHandle == "" {
		return outcome, true, errors.Join(errors.New("original start has no confirmed handle"), err)
	}
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return outcome, true, r.Store.MarkTrafficStepStarted(commit, intent)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func recordingID() string {
	var data [16]byte
	rand.Read(data[:])
	return hex.EncodeToString(data[:])
}
