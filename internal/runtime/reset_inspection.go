package runtime

import (
	"context"
	"encoding/json"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// inspect reads only the task accepted for this reset. Live execution may
// wait on pending. A recovery sweep performs at most one bounded read.
func (h *ResetHandoff) inspect(ctx context.Context, plan planner.Snapshot, a contract.RecoveryAttempt, wait bool) error {
	p := plan.Execution.Reset
	if p == nil || p.Route == nil || (a.OperationType != "reset" && a.OperationType != "check_mount") || !recordedHandle(a) || a.StepKey != p.Request.Step || h.Inspector == nil || h.Runs.DB == nil {
		return persistence.ErrResetPending
	}
	binding, err := json.Marshal(p)
	if err != nil {
		return err
	}
	call := machineQuery(a, binding)
	return h.pollResult(ctx, plan, a, call, wait)
}

func machineQuery(a contract.RecoveryAttempt, binding json.RawMessage) contract.ControlCall {
	return contract.ControlCall{
		RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID, OperationID: a.OperationID,
		Action: contract.ActionInspect, Provider: a.Provider, Executor: a.Executor, BindingDigest: a.BindingDigest,
		Binding: binding, Handle: a.Handle, Deadline: a.Deadline,
	}
}

func (h *ResetHandoff) pollResult(ctx context.Context, plan planner.Snapshot, a contract.RecoveryAttempt, call contract.ControlCall, wait bool) error {
	// Confirm saved results even after their original budget. A network
	// request still has to fit within that budget.
	call.RequestID = recordingID()
	status, err := savedMachineResult(ctx, h.Runs.ResetInspector(call, a.OperationType), a.Deadline)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithDeadline(ctx, a.Deadline)
	defer cancel()
	delay := time.Second
	for status == "" || status == "pending" {
		if err := ctx.Err(); err != nil {
			return err
		}
		status, err = h.readResult(ctx, plan, a.OperationType, call)
		if err != nil {
			return err
		}
		if status != "pending" || !wait {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
			delay = min(delay*2, 5*time.Second)
		}
		call.RequestID = recordingID()
	}
	if status != "ready" {
		return persistence.ErrResetPending
	}
	// A fresh mount observation still requires the deployed baseline check.
	return nil
}

func (h *ResetHandoff) readResult(ctx context.Context, plan planner.Snapshot, action string, c contract.ControlCall) (string, error) {
	router, err := h.Inspector(plan, action, c)
	if err != nil {
		return "", err
	}
	ledger := h.Runs.ResetInspector(c, action)
	d := RecordedDispatch{Ledger: ledger, Router: router}
	out, err := d.Control(ctx, c)
	if !out.Stored && out.Fact.ResultID != "" {
		save, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		out, err = d.RetryReceipt(save, out)
	}
	if err != nil {
		return "", err
	}
	if !out.Stored || out.Fact.Delivery != contract.Dispatched || out.Fact.Snapshot == nil {
		return "", persistence.ErrResetPending
	}
	status := out.Fact.Snapshot.RemoteStatus
	if status == "pending" {
		return status, nil
	}
	saved, err := savedMachineResult(ctx, ledger, c.Deadline)
	if err != nil {
		return "", err
	}
	if saved == "" || saved != status {
		return "", persistence.ErrReceiptConflict
	}
	return saved, nil
}

func savedMachineResult(ctx context.Context, ledger persistence.ResetInspector, deadline time.Time) (string, error) {
	fact, err := ledger.Terminal(ctx)
	if err != nil || fact.Snapshot == nil {
		return "", err
	}
	if fact.ObservedAt.After(deadline) {
		return "", persistence.ErrResetPending
	}
	if m := fact.Snapshot.Mount; m != nil {
		issued, err := ledger.MountIssuedAt(ctx)
		if err != nil {
			return "", err
		}
		if !freshMount(*m, issued, fact.ObservedAt) {
			return "", persistence.ErrResetPending
		}
	}
	return fact.Snapshot.RemoteStatus, nil
}

func freshMount(m contract.MountObservation, issued, observed time.Time) bool {
	return m.RootLVM && m.Health == "healthy" && m.CheckedAt.After(issued) && !m.CheckedAt.After(observed)
}
