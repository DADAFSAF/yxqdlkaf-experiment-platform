package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

var errTaskCleanupPending = errors.Join(errOriginalNeedsReview, errors.New("HTTP task exited, awaiting release"))
var errTaskUnconfirmed = errors.Join(errOriginalNeedsReview, errors.New("original HTTP task is not confirmed released"))

func taskHandle(op contract.OperationIntent, saved string) string {
	if saved != "" {
		return saved
	}
	if serverAssignedHandle(op) {
		return "lookup:" + op.OperationID
	}
	return op.OperationID
}

func serverAssignedHandle(op contract.OperationIntent) bool {
	var b struct {
		Scope string `json:"handle_scope"`
	}
	return json.Unmarshal(op.Binding, &b) == nil && b.Scope == "http-task-lookup"
}

func taskCanStop(op contract.OperationIntent) bool {
	var b struct {
		Scope       string `json:"handle_scope"`
		InspectOnly bool   `json:"inspect_only"`
	}
	return json.Unmarshal(op.Binding, &b) == nil && (b.Scope == "http-task" || b.Scope == "http-task-lookup") && !b.InspectOnly
}

const taskCleanupBudget = 10 * time.Second

// Receipt storage may outlive a cancelled call. The independent write
// budget cannot extend the tool deadline or issue a second control call.
func (d RecordedDispatch) taskControl(ctx context.Context, call contract.ControlCall) (DispatchOutcome, error) {
	out, err := d.Control(ctx, call)
	if out.Stored || out.Fact.ResultID == "" || errors.Is(err, persistence.ErrReceiptConflict) {
		return out, err
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return d.RetryReceipt(save, out)
}

// Every observation receives a new internal call ID. Only a terminal read
// proving release can finish a task, including after a lost creation reply.
func (d RecordedDispatch) inspectTask(ctx context.Context, op contract.OperationIntent, handle *string, result *persistence.TrafficCompletion, failure string, cleanupBy time.Time, onObserved func(DispatchOutcome) error) (bool, error) {
	deadline := controlDeadline(ctx, 2*time.Second)
	call := originalControlCall(op, *handle, contract.ActionInspect, deadline)
	call.WaitFailure = failure
	call.CleanupDeadline = cleanupBy
	out, err := d.taskControl(ctx, call)
	if !out.Stored {
		return false, errors.Join(errTaskUnconfirmed, err)
	}
	// A persisted tool timeout is an observation gap, not a database outage.
	if err != nil || out.Fact.Delivery != contract.Dispatched || out.Fact.Snapshot == nil {
		return false, errTaskUnconfirmed
	}
	s := out.Fact.Snapshot
	lookup := strings.HasPrefix(*handle, "lookup:")
	if lookup {
		if s.ResolvedHandle == "" || strings.HasPrefix(s.ResolvedHandle, "lookup:") {
			return false, errTaskUnconfirmed
		}
		*handle = s.ResolvedHandle
	}
	if onObserved != nil {
		if err := onObserved(out); err != nil {
			return false, err
		}
	}
	if lookup {
		return d.inspectTask(ctx, op, handle, result, failure, cleanupBy, onObserved)
	}
	if s.Exited && (!s.Reclaimed || s.CleanupPending) {
		return false, errTaskCleanupPending
	}
	if !s.Exited {
		return false, nil
	}
	result.Remote = &evaluation.RemoteObservation{Step: op.StepKey, OperationID: *handle, Status: s.RemoteStatus, Facts: s.RemoteFacts}
	if failure == "" && !op.Deadline.IsZero() && !out.Fact.ObservedAt.Before(op.Deadline) {
		failure = "task_wait_timeout"
	}
	result.FailureCode = failure
	if failure == "" && s.RemoteStatus != "succeeded" {
		result.FailureCode = "remote_" + s.RemoteStatus
	}
	return true, nil
}

func (r *TrafficRuntime) collectHTTPTask(ctx context.Context, op contract.OperationIntent, original DispatchOutcome, result *persistence.TrafficCompletion, state *trafficRunControl) error {
	handle := taskHandle(op, original.Fact.StartHandle)
	exited := false
	readiness := state.readiness[op.StepKey]
	live := readiness == contract.TaskLiveV1
	published := false
	needStart := original.Fact.Delivery == contract.DispatchUnknown
	interval := 250 * time.Millisecond
	if live {
		interval = 500 * time.Millisecond
		defer state.gate.observeLive(op.StepKey, time.Time{})
	}
	for ctx.Err() == nil {
		sampleStart := time.Now()
		onObserved := func(out DispatchOutcome) error {
			// A lost start can be confirmed by a committed lookup or by a
			// direct observation of a pre-addressed job. Lookup alone is
			// never a running sample and cannot open a dependency gate.
			if needStart {
				if err := r.Store.MarkTrafficStepStarted(ctx, op); err != nil {
					return err
				}
				needStart = false
			}
			if exited || out.Fact.Snapshot.RemoteStatus != "running" || (!live && (published || readiness != contract.TaskRunningV1)) {
				return nil
			}
			if published {
				state.gate.observeLive(op.StepKey, minTime(sampleStart.Add(3*time.Second), op.Deadline))
				return nil
			}
			if err := r.publishReady(ctx, op, out, state, live, sampleStart); err != nil {
				return err
			}
			published = true
			return nil
		}
		done, err := r.Dispatch.inspectTask(ctx, op, &handle, result, "", time.Time{}, onObserved)
		if live && (err != nil || done) {
			state.gate.observeLive(op.StepKey, time.Time{})
		}
		if done {
			return nil
		}
		exited = exited || errors.Is(err, errTaskCleanupPending)
		if err != nil && persistence.StorageInterrupted(err) && ctx.Err() == nil {
			state.mu.Lock()
			state.enterStorageOutage(time.Time{})
			state.mu.Unlock()
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}
	}
	failure := "run_cancelled"
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		failure = "task_wait_timeout"
	}
	if errors.Is(context.Cause(ctx), errDependencyLost) {
		failure = "dependency_lost"
	}
	if errors.Is(context.Cause(ctx), errTrafficStorageOutage) {
		failure = "storage_outage"
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskCleanupBudget)
	cleanupBy, _ := cleanup.Deadline()
	defer cancel()
	// Neither a timeout nor a stale response proves current ownership.
	// Recheck the original task before any stop, for either handle scheme.
	if !exited {
		done, err := r.Dispatch.inspectTask(cleanup, op, &handle, result, failure, cleanupBy, nil)
		if done {
			return nil
		}
		if err != nil && !errors.Is(err, errTaskCleanupPending) {
			return err
		}
		exited = errors.Is(err, errTaskCleanupPending)
	}
	if !exited && taskCanStop(op) {
		stop := originalControlCall(op, handle, contract.ActionStop, controlDeadline(cleanup, trafficStopBudget))
		stop.CleanupDeadline = cleanupBy
		stop.WaitFailure = failure
		if stopped, stopErr := r.finishTrafficProcess(cleanup, state, stop, op, original); !stopped.Stored && persistence.StorageInterrupted(stopErr) {
			return stopErr
		}
	}
	for cleanup.Err() == nil {
		done, err := r.Dispatch.inspectTask(cleanup, op, &handle, result, failure, cleanupBy, nil)
		if done {
			return nil
		}
		if err != nil && persistence.StorageInterrupted(err) {
			return err
		}
		select {
		case <-cleanup.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
	return errTaskUnconfirmed
}

// A crash may precede the first cleanup call. Reconstruct the local decision
// from the original clock and durable facts, never from the new query budget.
func taskWaitAtRecovery(a contract.RecoveryAttempt, now time.Time) (string, time.Time) {
	if a.WaitFailure != "" {
		return a.WaitFailure, time.Time{}
	}
	if a.StopRequestedAt != nil && (a.Deadline.IsZero() || a.StopRequestedAt.Before(a.Deadline)) &&
		(a.ReleaseObservedAt == nil || !a.ReleaseObservedAt.Before(*a.StopRequestedAt)) {
		return "run_cancelled", time.Time{}
	}
	if a.ReleaseObservedAt != nil {
		now = *a.ReleaseObservedAt
	}
	if !a.Deadline.IsZero() && !now.Before(a.Deadline) {
		return "task_wait_timeout", time.Time{}
	}
	if a.ReleaseObservedAt != nil {
		// A timely receipt survived. A later recheck cannot make it late.
		return "", time.Time{}
	}
	return "", a.Deadline
}

func recoverHTTPTask(r TrafficRecovery, ctx context.Context, a contract.RecoveryAttempt, _ planner.ExecutionStep, result *persistence.TrafficCompletion, review bool) error {
	if confirmedNonDelivery(a) {
		return r.recoverAttempt(ctx, a, result)
	}
	if !recordedStart(a) {
		return errTaskUnconfirmed
	}
	op := contract.OperationIntent{RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID, OperationID: a.OperationID, Provider: a.Provider, Executor: a.Executor, Binding: a.Binding, BindingDigest: a.BindingDigest}
	handle := taskHandle(op, a.Handle)
	failure, deadline := taskWaitAtRecovery(a, time.Now())
	op.Deadline = deadline
	var cleanupBy time.Time
	if !review {
		cleanupBy = recoveryDeadline(ctx, a, taskCleanupBudget)
		if !time.Now().Before(cleanupBy) {
			return errTaskUnconfirmed
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, cleanupBy)
		defer cancel()
	}
	// A verified exit without release is not a reason to stop the task.
	// Wait only inside this attempt's original cleanup window. Manual
	// review remains one read, and uncertain identity is never retried here.
	inspect := func(reason string, stopAccepted bool) (bool, error) {
		exited := a.ExitObserved || a.Reclaimed
		for {
			done, err := r.Dispatch.inspectTask(ctx, op, &handle, result, reason, cleanupBy, nil)
			if done || review {
				return done, err
			}
			switch {
			case errors.Is(err, errTaskCleanupPending):
				exited = true
			case err != nil:
				return false, err
			case exited:
				// A stale running reply cannot reverse a confirmed exit.
				return false, errTaskUnconfirmed
			case !stopAccepted:
				return false, nil
			}
			select {
			case <-ctx.Done():
				return false, errTaskUnconfirmed
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	done, err := inspect(failure, a.StopRecorded && a.StopAccepted)
	if done || err != nil {
		return err
	}
	// A pre-stop read can persist the wait failure before a crash. Only
	// a recorded stop or observed exit rules out a first stop on a stoppable task.
	if !review && taskCanStop(op) && !a.StopRecorded && !a.ExitObserved && !a.Reclaimed {
		stop := originalControlCall(op, handle, contract.ActionStop, controlDeadline(ctx, trafficStopBudget))
		stop.CleanupDeadline = cleanupBy
		stop.WaitFailure, _ = taskWaitAtRecovery(a, time.Now())
		if stop.WaitFailure == "" {
			stop.WaitFailure = "recovery_interrupted"
		}
		stopped, stopErr := r.Dispatch.taskControl(ctx, stop)
		if !stopped.Stored || ctx.Err() != nil {
			return errors.Join(errTaskUnconfirmed, stopErr, ctx.Err())
		}
		done, err = inspect(stop.WaitFailure, stopErr == nil && stopped.Fact.Delivery == contract.Dispatched)
		if done || err != nil {
			return err
		}
	}
	return errTaskUnconfirmed
}

func validTaskLink(steps []planner.ExecutionStep, parent, child planner.ExecutionStep) bool {
	return len(steps) == 2 && parent.Binding.Readiness == contract.TaskLiveV1 && child.AdapterContract == parent.AdapterContract && !child.Binding.InspectOnly
}

// HTTP tasks release the start slot on acceptance. Only the live evidence
// window, not a local process reservation, spans the two starts.
func sustainTask(ctx context.Context, _ RecordedDispatch, c *trafficRunControl, parent, child planner.ExecutionStep) (sustainedLink, error) {
	if err := c.gate.bindLive(ctx, parent.ID, child.ID); err != nil {
		return sustainedLink{}, err
	}
	return sustainedLink{finish: func() error { c.gate.disposeLive(); return nil }}, nil
}
