package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

var errReadinessUnconfirmed = errors.New("original readiness evidence unconfirmed")

var errHarnessCleanupPending = errors.New("Harness task ended with remote cleanup still unconfirmed")

func (r *TrafficRuntime) collectHarness(ctx context.Context, intent contract.OperationIntent, original DispatchOutcome, result *persistence.TrafficCompletion, state *trafficRunControl) error {
	reply, err := r.observeHarness(ctx, intent, original.Fact.StartHandle, state)
	var waitingFailure string
	if errors.Is(err, errHarnessCleanupPending) {
		reply, err = r.reconcileHarnessReadOnly(intent, original.Fact.StartHandle)
		if err != nil {
			return err
		}
	} else if err != nil {
		// A storage interruption is a reason to stop using the original confirmed binding.
		if !reply.Stored && persistence.StorageInterrupted(err) && ctx.Err() == nil {
			state.mu.Lock()
			state.enterStorageOutage(time.Time{})
			state.mu.Unlock()
		} else if ctx.Err() == nil {
			return err
		}
		switch {
		case errors.Is(context.Cause(ctx), errDependencyLost):
			waitingFailure = "dependency_lost"
		case errors.Is(context.Cause(ctx), errTrafficStorageOutage):
			waitingFailure = "storage_outage"
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			waitingFailure = "harness_wait_deadline_exceeded"
		case errors.Is(context.Cause(ctx), errReadinessUnconfirmed):
			waitingFailure = "readiness_unconfirmed"
		case errors.Is(context.Cause(ctx), errRunCancelled):
			waitingFailure = "run_cancelled"
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		stop := originalControlCall(intent, original.Fact.StartHandle, contract.ActionStop, time.Now().Add(trafficStopBudget))
		stop.WaitFailure = waitingFailure
		stopped, stopErr := r.finishTrafficProcess(cleanup, state, stop, intent, original)
		if !stopped.Stored && stopped.Fact.ResultID != "" && !persistence.StorageInterrupted(stopErr) {
			stopped, stopErr = r.Dispatch.RetryReceipt(cleanup, stopped)
		}
		cancel()
		if stopErr != nil && !stopped.Stored && !persistence.StorageInterrupted(stopErr) {
			return stopErr
		}
		// From here onward the original task is observed without issuing another stop.
		reply, err = r.reconcileHarnessReadOnly(intent, original.Fact.StartHandle)
		if err != nil {
			return err
		}
	}
	if errors.Is(context.Cause(ctx), errDependencyLost) {
		waitingFailure = "dependency_lost"
	}
	applyHarnessObservation(result, original.Fact.StartHandle, reply.Fact.Snapshot, waitingFailure)
	return nil
}

func (r *TrafficRuntime) reconcileHarnessReadOnly(intent contract.OperationIntent, handle string) (DispatchOutcome, error) {
	delay := 2 * time.Second
	for {
		if err := r.Parent.Err(); err != nil {
			return DispatchOutcome{}, err
		}
		reply, err := r.inspectHarness(r.Parent, intent, handle)
		if err == nil && reply.Fact.Snapshot.Reclaimed {
			return reply, nil
		}
		if err != nil && !reply.Stored && !persistence.StorageInterrupted(err) {
			return reply, err
		}
		timer := time.NewTimer(delay)
		delay = min(delay*2, 30*time.Second)
		select {
		case <-r.Parent.Done():
			timer.Stop()
			return DispatchOutcome{}, r.Parent.Err()
		case <-timer.C:
		}
	}
}

func (r *TrafficRuntime) observeHarness(ctx context.Context, intent contract.OperationIntent, handle string, state *trafficRunControl) (DispatchOutcome, error) {
	live := state.readiness[intent.StepKey] == contract.HarnessLiveV1
	if live {
		defer state.gate.observeLive(intent.StepKey, time.Time{})
	}
	awaitReady := live || state.readiness[intent.StepKey] == contract.HarnessRunningV1
	for {
		if err := ctx.Err(); err != nil {
			return DispatchOutcome{}, err
		}
		sampleStart := time.Now()
		reply, err := r.inspectHarness(ctx, intent, handle)
		running := err == nil && harnessReady(reply, intent, handle)
		if live && !awaitReady {
			var until time.Time
			if running {
				until = minTime(sampleStart.Add(3*time.Second), intent.Deadline)
			}
			state.gate.observeLive(intent.StepKey, until)
		}
		if err != nil && (!reply.Stored || !errors.Is(err, provider.ErrHarnessObservationUnavailable)) {
			return reply, err
		}
		if awaitReady && running {
			if ctx.Err() != nil {
				return reply, ctx.Err()
			}
			if err := r.publishReady(ctx, intent, reply, state, live, sampleStart); err != nil {
				return reply, err
			}
			awaitReady = false
		}
		if err == nil && reply.Fact.Snapshot.Reclaimed {
			return reply, nil
		}
		if err == nil && reply.Fact.Snapshot.CleanupPending {
			return reply, errHarnessCleanupPending
		}
		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return DispatchOutcome{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func (r *TrafficRuntime) inspectHarness(ctx context.Context, intent contract.OperationIntent, handle string) (DispatchOutcome, error) {
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	deadline, _ := probe.Deadline()
	reply, err := r.Dispatch.Control(probe, originalControlCall(intent, handle, contract.ActionInspect, deadline))
	if !reply.Stored && reply.Fact.ResultID != "" {
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		reply, err = r.Dispatch.RetryReceipt(save, reply)
		cancel()
	}
	if err != nil || !reply.Stored || reply.Fact.Snapshot == nil {
		return reply, errors.Join(errors.New("original Harness state remains unconfirmed"), err)
	}
	return reply, nil
}

func originalControlCall(intent contract.OperationIntent, handle string, action contract.Action, deadline time.Time) contract.ControlCall {
	return contract.ControlCall{RunID: intent.RunID, StepKey: intent.StepKey, AttemptID: intent.AttemptID, OperationID: intent.OperationID,
		RequestID: recordingID(), Action: action, Provider: intent.Provider, Executor: intent.Executor, Binding: intent.Binding,
		BindingDigest: intent.BindingDigest, Handle: handle, Deadline: deadline}
}

func applyHarnessObservation(result *persistence.TrafficCompletion, handle string, snapshot *contract.OperationSnapshot, waitFailure string) {
	result.Remote = &evaluation.RemoteObservation{Step: result.StepKey, TaskID: handle, Status: snapshot.RemoteStatus, Facts: snapshot.RemoteFacts}
	result.FailureCode = waitFailure
	if waitFailure == "" && snapshot.RemoteStatus != "succeeded" {
		result.FailureCode = "harness_" + snapshot.RemoteStatus
	}
}

func harnessReady(reply DispatchOutcome, intent contract.OperationIntent, handle string) bool {
	fact := reply.Fact
	call := fact.Call
	s := fact.Snapshot
	return reply.Stored && fact.Delivery == contract.Dispatched && fact.ErrorCode == "" &&
		call.Action == contract.ActionInspect && call.RunID == intent.RunID && call.AttemptID == intent.AttemptID &&
		call.OperationID == intent.OperationID && call.StepKey == intent.StepKey && call.Handle == handle && handle != "" &&
		s != nil && s.RemoteStatus == "running" && !s.Exited && !s.Reclaimed && !s.CleanupPending &&
		!fact.ObservedAt.IsZero() && fact.ObservedAt.Before(intent.Deadline)
}

func (r *TrafficRuntime) publishReady(ctx context.Context, intent contract.OperationIntent, reply DispatchOutcome, state *trafficRunControl, live bool, sampleStart time.Time) error {
	writeErr := r.Store.RecordStepReady(ctx, reply.Fact)
	if errors.Is(writeErr, persistence.ErrExecutionWriteUnknown) && ctx.Err() == nil {
		writeErr = r.Store.RecordStepReady(ctx, reply.Fact)
	}
	if writeErr != nil {
		// A live original still needs stop and reconciliation if its
		// readiness cannot be recorded. Never publish an uncertain fact.
		if ctx.Err() == nil {
			state.mu.Lock()
			if persistence.StorageInterrupted(writeErr) {
				state.enterStorageOutage(time.Time{})
			} else {
				state.gate.Close()
				state.stop(errors.Join(errReadinessUnconfirmed, writeErr))
			}
			state.mu.Unlock()
		}
		return writeErr
	}
	if live {
		state.gate.observeLive(intent.StepKey, minTime(sampleStart.Add(3*time.Second), intent.Deadline))
	}

	state.readyEvents <- stepResult{readyStep: intent.StepKey}
	return nil
}
