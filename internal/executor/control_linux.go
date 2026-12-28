package executor

import (
	"context"
	"errors"
	"os"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Control runs a native inspection or stop in capacity separate from ordinary starts.
func (p *LocalProcesses) Control(ctx context.Context, call contract.ControlCall) (ProcessSnapshot, contract.Delivery, error) {
	slots, err := controlCapacity(call, p.inspectSlots, p.stopSlots)
	if err != nil {
		return ProcessSnapshot{}, contract.NotDispatched, err
	}
	ref := ProcessRef{RunID: call.RunID, AttemptID: call.AttemptID, OperationID: call.OperationID, Handle: call.Handle}
	ctx, cancel := context.WithDeadline(ctx, call.Deadline)
	defer cancel()
	select {
	case <-ctx.Done():
		return ProcessSnapshot{}, contract.NotDispatched, ctx.Err()
	case slots <- struct{}{}:
		defer func() { <-slots }()
	}
	if err := ctx.Err(); err != nil {
		return ProcessSnapshot{}, contract.NotDispatched, err
	}
	if call.Action == contract.ActionInspect {
		state, err := p.Inspect(ref)
		if err != nil {
			return ProcessSnapshot{}, contract.NotDispatched, err
		}
		return state, contract.Dispatched, nil
	}
	if _, err := p.find(ref); errors.Is(err, ErrProcessUnverified) {
		return p.recoverStop(ctx, ref)
	}
	return p.stop(ctx, ref)
}

// Wait waits for the original process to exit and for its cgroup to be empty.
// It only observes local state and does not cancel the process.
func (p *LocalProcesses) Wait(ctx context.Context, ref ProcessRef) error {
	process, err := p.find(ref)
	if err != nil {
		return err
	}
	select {
	case <-process.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RequestFinish signals the original process without killing it. A dispatched
// marker is only an acknowledgement. Wait and Inspect still own completion.
func (p *LocalProcesses) RequestFinish(ctx context.Context, ref ProcessRef) (ProcessSnapshot, contract.Delivery, error) {
	select {
	case <-ctx.Done():
		return ProcessSnapshot{}, contract.NotDispatched, ctx.Err()
	case p.stopSlots <- struct{}{}:
		defer func() { <-p.stopSlots }()
	}
	proc, err := p.find(ref)
	if err != nil {
		return ProcessSnapshot{}, contract.NotDispatched, err
	}
	// Pin the private workspace until the exclusive marker creation is complete.
	proc.mu.Lock()
	defer proc.mu.Unlock()
	state := proc.snapshot
	if proc.stopFile == "" || state.Exited || state.Reaped {
		return state, contract.NotDispatched, errors.New("original process cannot finish cooperatively")
	}
	root, err := os.OpenRoot(proc.work)
	if err != nil {
		return state, contract.NotDispatched, err
	}
	defer root.Close()
	if err := ctx.Err(); err != nil {
		return state, contract.NotDispatched, err
	}
	marker, err := root.OpenFile(proc.stopFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return state, contract.NotDispatched, err
	}
	if err := marker.Close(); err != nil {
		return state, contract.DispatchUnknown, err
	}
	return state, contract.Dispatched, nil
}
