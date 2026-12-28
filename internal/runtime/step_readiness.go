package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

var errReadinessUnconfirmed = errors.New("original readiness evidence unconfirmed")

func originalControlCall(intent contract.OperationIntent, handle string, action contract.Action, deadline time.Time) contract.ControlCall {
	return contract.ControlCall{RunID: intent.RunID, StepKey: intent.StepKey, AttemptID: intent.AttemptID, OperationID: intent.OperationID,
		RequestID: recordingID(), Action: action, Provider: intent.Provider, Executor: intent.Executor, Binding: intent.Binding,
		BindingDigest: intent.BindingDigest, Handle: handle, Deadline: deadline}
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
