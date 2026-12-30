package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"go.opentelemetry.io/otel/propagation"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type stepExecution struct {
	run         persistence.AcceptedRun
	step        planner.ExecutionStep
	inputs      map[string]contract.Ref
	worker      *stepResult
	control     *trafficRunControl
	reservation *contract.ModelReservation
	deadline    time.Time
}

func (r *TrafficRuntime) executeTrafficStep(ctx context.Context, x stepExecution) error {
	worker, deadline, step := x.worker, x.deadline, x.step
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
	policy, err := r.Policies.policyFor(step)
	if err != nil {
		return err
	}
	intent, err := x.intent(policy)
	if err != nil {
		return err
	}
	handoff, err := PrepareIntent(stepCtx, r.Lifecycle, r.Store, intent, x.inputs)
	if err != nil {
		return x.prepareFailure(ctx, err)
	}
	if policy.prepared != nil {
		return policy.prepared(r, stepCtx, intent, handoff, x.control, step, result)
	}
	return r.launchStep(ctx, stepCtx, x, policy, intent, handoff)
}

func (x stepExecution) intent(policy stepPolicy) (intent contract.OperationIntent, err error) {
	step, inputs, run, control, reservation, deadline := x.step, x.inputs, x.run, x.control, x.reservation, x.deadline
	binding, err := json.Marshal(step.Binding)
	if err != nil {
		return intent, err
	}
	payload := step.Intent
	if policy.bind != nil {
		payload, err = policy.bind(payload, inputs)
		if err != nil {
			return intent, err
		}
	}
	intent = contract.OperationIntent{SlotGroup: control.overlap.groupFor(step.ID), ModelReservation: reservation, RunID: run.RunID, StepKey: step.ID, AttemptID: recordingID(), AttemptNo: 1, OperationID: recordingID(),
		Action: contract.ActionStart, Provider: step.Binding.ProviderImplementation, Executor: step.Binding.ExecutorImplementation,
		Binding: binding, BindingDigest: step.Binding.ContractDigest, Payload: payload, RecordedAt: time.Now(), Deadline: deadline}
	if policy.identify != nil {
		if err := policy.identify(&intent); err != nil {
			return intent, err
		}
	}
	return intent, nil
}

func (x stepExecution) prepareFailure(ctx context.Context, err error) error {
	result, control := &x.worker.completion, x.control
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
	}
	return err
}

func (r *TrafficRuntime) launchStep(ctx, stepCtx context.Context, x stepExecution, policy stepPolicy, intent contract.OperationIntent, handoff *IntentHandoff) error {
	worker, control, deadline, result := x.worker, x.control, x.deadline, &x.worker.completion
	headers := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(stepCtx, headers)
	startCtx, finishStart := context.WithDeadline(propagation.TraceContext{}.Extract(r.Parent, headers), deadline)
	started, persisted, err := r.start(startCtx, intent, handoff, control, nil)
	finishStart()
	worker.process = started.Process
	if persisted {
		result.AttemptID = intent.AttemptID
	}
	if policy.lookupByOperation && started.Stored && started.Fact.Delivery == contract.DispatchUnknown {
		return r.collectExecutionStep(stepCtx, intent, started, policy, result, control)
	}
	if started.Stored && started.Fact.Delivery == contract.NotDispatched {
		return x.notSent(ctx, started)
	}
	if err != nil {
		if started.Stored && started.Fact.Delivery == contract.Dispatched && started.Fact.StartHandle != "" && persistence.StorageInterrupted(err) {
			control.mu.Lock()
			control.enterStorageOutage(time.Time{})
			control.mu.Unlock()
			return r.collectExecutionStep(stepCtx, intent, started, policy, result, control)
		}
		return x.startFailure(ctx, started, persisted, err)
	}
	return r.collectExecutionStep(stepCtx, intent, started, policy, result, control)
}

func (x stepExecution) notSent(ctx context.Context, started DispatchOutcome) error {
	control, result := x.control, &x.worker.completion
	cancelled, err := control.decision()
	if err != nil {
		return err
	}
	result.FailureCode = notDispatchedCode(started.Fact.ErrorCode, "step_not_dispatched")
	if errors.Is(context.Cause(ctx), errDependencyLost) {
		result.FailureCode = "dependency_lost"
	}
	if cancelled {
		result.FailureCode = "run_cancelled"
	}
	return nil
}

func (x stepExecution) startFailure(ctx context.Context, started DispatchOutcome, persisted bool, err error) error {
	control, result := x.control, &x.worker.completion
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
