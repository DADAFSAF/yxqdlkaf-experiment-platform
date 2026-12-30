package runtime

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"

	"errors"
	"go.opentelemetry.io/otel/propagation"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

// ErrUnsupportedPlan means this execution assembly cannot run the frozen plan.
var ErrUnsupportedPlan = errors.New("plan is outside the registered execution contract")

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

// TrafficRuntime provides the single execution lane. Its parent
// context owns workers independently of the HTTP submission context.
type TrafficRuntime struct {
	MaxActiveSteps      *uint16
	Policies            StepPolicies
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

	submitOnce sync.Once
	submitting chan struct{}
	pending    *pendingAdmission
	mu         sync.Mutex
	workers    sync.WaitGroup
	closed     bool
	active     *trafficRunControl
}

// Submit finds an earlier acceptance before checking the current generation.
// A newly accepted Run starts at most one worker while owning the pipeline slot.
func (r *TrafficRuntime) Submit(ctx context.Context, key string, request persistence.Submission) (persistence.AcceptedRun, error) {
	prefix, suffix, ok := strings.Cut(key, ":")
	if !ok || prefix == "" || suffix == "" || len(key) > 256 || request.PlanID == "" || request.PlanDigest == "" {
		return persistence.AcceptedRun{}, ErrUnsupportedPlan
	}
	if err := ctx.Err(); err != nil {
		return persistence.AcceptedRun{}, err
	}
	return r.submitOrLookup(ctx, prefix, key, request)
}

func (r *TrafficRuntime) submitOrLookup(ctx context.Context, prefix, key string, request persistence.Submission) (persistence.AcceptedRun, error) {
	r.submitOnce.Do(func() { r.submitting = make(chan struct{}, 1) })
	select {
	case r.submitting <- struct{}{}:
	default:
		// A committed receipt is independent of the current preflight. A miss
		// must be checked again after waiting: the owner may commit this key.
		accepted, err := r.Store.FindAccepted(ctx, key, request)
		if !errors.Is(err, sql.ErrNoRows) {
			return accepted, err
		}
		select {
		case r.submitting <- struct{}{}:
		case <-ctx.Done():
			return persistence.AcceptedRun{}, ctx.Err()
		case <-r.Parent.Done():
			return persistence.AcceptedRun{}, ErrIntakePaused
		}
	}
	defer func() { <-r.submitting }()
	if err := ctx.Err(); err != nil {
		return persistence.AcceptedRun{}, err
	}
	return r.submitSerial(ctx, prefix, key, request)
}

// submitSerial serializes the last lookup, preflight and durable admission.
func (r *TrafficRuntime) submitSerial(ctx context.Context, prefix, key string, request persistence.Submission) (persistence.AcceptedRun, error) {
	accepted, err := r.Store.FindAccepted(ctx, key, request)
	if !errors.Is(err, sql.ErrNoRows) {
		return accepted, err
	}
	if prefix != r.Generation {
		return persistence.AcceptedRun{}, ErrSubmissionGeneration
	}
	plan, err := r.submissionSnapshot(ctx, request)
	if err != nil {
		return persistence.AcceptedRun{}, err
	}
	if err := r.checkSubmissionPlan(ctx, request, plan); err != nil {
		return persistence.AcceptedRun{}, err
	}
	return r.admit(ctx, key, request, plan)
}

func (r *TrafficRuntime) submissionSnapshot(ctx context.Context, request persistence.Submission) (planner.Snapshot, error) {
	plan, err := r.Plans.Find(ctx, request.PlanID)
	if err == nil && plan.Generation != r.Generation {
		return planner.Snapshot{}, ErrPlanGeneration
	}
	if gateErr := r.checkSubmissionGate(); gateErr != nil {
		return planner.Snapshot{}, gateErr
	}
	if err != nil {
		return planner.Snapshot{}, err
	}
	if plan.Digest != request.PlanDigest {
		return planner.Snapshot{}, persistence.ErrPlanReferenceMismatch
	}
	return plan, nil
}

func (r *TrafficRuntime) checkSubmissionGate() error {
	r.mu.Lock()
	closed, pending := r.closed || r.Parent.Err() != nil, r.pending != nil
	r.mu.Unlock()
	if pending {
		return ErrRecoveryPending
	}
	if closed || r.deploymentPaused() {
		return ErrIntakePaused
	}
	return r.Gate.checkIntake()
}

func (r *TrafficRuntime) checkSubmissionPlan(ctx context.Context, request persistence.Submission, plan planner.Snapshot) error {
	if request.RetryOf != "" {
		sourceStore, ok := r.Store.(interface {
			RetrySource(context.Context, string, string) (planner.Snapshot, error)
		})
		if !ok {
			return ErrUnsupportedPlan
		}
		original, err := sourceStore.RetrySource(ctx, request.RetryOf, "")
		if err != nil {
			return err
		}
		if err := persistence.MatchRetry(original, plan); err != nil {
			return err
		}
	}
	if _, err := r.Policies.executionPolicies(plan.Execution.Steps); err != nil {
		return err
	}
	return r.CheckPlan(ctx, plan)
}

func (r *TrafficRuntime) checkLockedAdmission(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.closed || r.Parent.Err() != nil {
		return ErrIntakePaused
	}
	if source, ok := r.Store.(taskCaseSource); ok {
		if _, err := r.Gate.syncCases(ctx, source); err != nil {
			return errors.Join(ErrRecoveryPending, err)
		}
	}
	// The case scan can block. Recheck admission after it, under the same
	// lock used to confirm a pause, through acquisition and commit resolution.
	if r.deploymentPaused() || r.Parent.Err() != nil {
		return ErrIntakePaused
	}
	return ctx.Err()
}

func (r *TrafficRuntime) admit(ctx context.Context, key string, request persistence.Submission, plan planner.Snapshot) (persistence.AcceptedRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.checkLockedAdmission(ctx); err != nil {
		return persistence.AcceptedRun{}, err
	}
	runID := recordingID()
	slot, err := r.Gate.acquire(runID, request.RetryOf, plan.Execution.Steps)
	if err != nil {
		return persistence.AcceptedRun{}, err
	}
	admission := persistence.Admission{Submission: request, RunID: runID, RequestID: recordingID(), Source: "api",
		IdempotencyKey: key, PlanGeneration: r.Generation, AcceptedAt: time.Now(), ArtifactRetention: persistence.DefaultUploadRetention}
	headers := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, headers)
	admission.Traceparent, admission.Tracestate = headers["traceparent"], headers["tracestate"]
	accepted, err := r.Store.Accept(ctx, admission)
	if err != nil || accepted.RunID != runID {
		var unknown *persistence.UnconfirmedAdmission
		if errors.As(err, &unknown) {
			r.resolveLater(slot, admission, unknown.TransactionID, plan)
		} else if !errors.Is(err, persistence.ErrAdmissionCommitUnknown) {
			r.Gate.ReleaseConfirmed(slot)
		}
		return accepted, err
	}
	return r.startAccepted(slot, accepted, plan, admission)
}

// startAccepted requires r.mu and the original slot. HTTP retries never enter here.
func (r *TrafficRuntime) startAccepted(slot *RunSlot, accepted persistence.AcceptedRun, plan planner.Snapshot, admission persistence.Admission) (persistence.AcceptedRun, error) {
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
	parent := propagation.TraceContext{}.Extract(r.Parent, propagation.MapCarrier{"traceparent": admission.Traceparent, "tracestate": admission.Tracestate})
	runCtx, stop := context.WithCancelCause(parent)
	control := &trafficRunControl{gate: startGate, stop: stop}
	if accepted.StopRequested {
		control.applyCancellation(persistence.CancelResult{StopRequested: true, Status: accepted.Status})
	}
	r.active = control
	r.Gate.attach(slot, func() { startGate.Close(); stop(errDependencyLost) })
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
	hasReplay, err := r.Policies.executionPolicies(plan.Execution.Steps)
	if err != nil {
		return err
	}
	if err := r.scheduleSteps(ctx, run, plan.Execution, control); err != nil {
		return err
	}
	if err := r.reconcileStorage(control, nil); err != nil {
		return err
	}
	return r.finishTraffic(ctx, run, plan, control, hasReplay)
}

func (r *TrafficRuntime) finishTraffic(ctx context.Context, run persistence.AcceptedRun, plan planner.Snapshot, control *trafficRunControl, hasReplay bool) error {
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

func (r *TrafficRuntime) collectExecutionStep(ctx context.Context, intent contract.OperationIntent, start DispatchOutcome, policy stepPolicy, result *persistence.TrafficCompletion, state *trafficRunControl) error {
	if policy.remote != nil {
		return policy.remote(r, ctx, intent, start, result, state)
	}
	return r.collectTrafficStep(ctx, intent, start, policy.native, result, state)
}

func (r *TrafficRuntime) collectTrafficStep(ctx context.Context, intent contract.OperationIntent, original DispatchOutcome, policy nativePolicy, result *persistence.TrafficCompletion, state *trafficRunControl) error {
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
	} else if policy.wait != nil {
		waitErr = policy.wait(r, ctx, original.Process, intent, original.Load, state)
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
	if code := control.Fact.Snapshot.ToolFailure.Code(); code != "" {
		result.FailureCode = code
		return original.Process.ReleaseOutputs()
	}
	keep := policy.keepOnCancel && errors.Is(context.Cause(ctx), errRunCancelled)
	if waitErr != nil && !keep || control.Fact.Snapshot.ExitCode == nil || *control.Fact.Snapshot.ExitCode != 0 {
		result.FailureCode = policy.interrupted
		if policy.failure != nil {
			result.FailureCode = policy.failure(waitErr)
		}
		if keep {
			result.FailureCode = "run_cancelled"
		}
		return original.Process.ReleaseOutputs()
	}
	err = policy.collect(r, cleanup, nativeOutput{intent: intent, ref: ref, result: result, state: state, release: original.Process.ReleaseOutputs})
	if keep && err == nil {
		result.FailureCode = "run_cancelled"
	}
	return err
}

func (r *TrafficRuntime) start(ctx context.Context, intent contract.OperationIntent, handoff *IntentHandoff, control *trafficRunControl, dependencyLost <-chan struct{}) (DispatchOutcome, bool, error) {
	if err := handoff.Persist(ctx); err != nil && !errors.Is(err, contract.ErrIntentCommitUnknown) {
		return DispatchOutcome{}, false, err
	}
	confirmed, err := handoff.Confirm(ctx)
	if err != nil {
		return DispatchOutcome{}, true, err
	}
	confirmed.dependencyLost = dependencyLost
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
