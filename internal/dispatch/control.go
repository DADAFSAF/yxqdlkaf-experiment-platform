package dispatch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Controller translates calls on the already-bound original operation.
type Controller interface {
	Control(context.Context, contract.ControlCall) (contract.ControlReceipt, error)
}

// ProviderBinding exposes the operations supported by the original contract.
// A retained control-only version need not continue accepting starts.
type ProviderBinding struct {
	Start      Starter
	Control    Controller
	OutageStop Controller
}

// Recovery uses the retained control binding even if new starts are disabled.
// Neither operation is allowed to send a new command to the tool.
type recoveryController interface {
	ReleaseRecovered(contract.RecoveryAttempt) error
	CleanRecovered(contract.RecoveryAttempt) error
}

func (d *Dispatcher) recovered(a contract.RecoveryAttempt) (recoveryController, error) {
	if a.IdentityConflict || !a.StartRecorded || a.NotDispatched || !a.Reclaimed ||
		a.RunID == "" || a.StepKey == "" || a.AttemptID == "" || a.OperationID == "" || a.Handle == "" {
		return nil, errors.New("recovery requires a confirmed original process and reclamation")
	}
	key := Binding{Provider: a.Provider, Executor: a.Executor, Digest: a.BindingDigest}
	original, ok := d.providers[key].Control.(recoveryController)
	if !ok {
		return nil, errors.New("original recovery binding unavailable")
	}
	return original, nil
}

// ReleaseRecovered routes group release through the original Provider.
func (d *Dispatcher) ReleaseRecovered(a contract.RecoveryAttempt) error {
	original, err := d.recovered(a)
	if err != nil {
		return err
	}
	return original.ReleaseRecovered(a)
}

// CleanRecovered routes post-commit workspace cleanup through the same binding.
func (d *Dispatcher) CleanRecovered(a contract.RecoveryAttempt) error {
	original, err := d.recovered(a)
	if err != nil {
		return err
	}
	return original.CleanRecovered(a)
}

// Control routes only exact original-operation inspect and stop requests.
// It does not consult the ordinary launch permit or current default Provider.
func (d *Dispatcher) Control(ctx context.Context, call contract.ControlCall) (contract.ControlReceipt, error) {
	return d.control(ctx, call, false)
}

// StopDuringOutage accepts only a stop tied to the original committed start
// receipt retained by the live Runtime. There is no external entry point.
func (d *Dispatcher) StopDuringOutage(ctx context.Context, call contract.ControlCall, intent contract.OperationIntent, original contract.ReceiptFact) (contract.ControlReceipt, error) {
	saved := original.Call
	if call.Action != contract.ActionStop || intent.Action != contract.ActionStart || saved.Action != contract.ActionStart ||
		original.ResultID == "" || original.ObservedAt.IsZero() || original.Delivery != contract.Dispatched || original.StartHandle == "" ||
		original.StartHandle != call.Handle || intent.RunID != call.RunID || intent.StepKey != call.StepKey ||
		intent.AttemptID != call.AttemptID || intent.OperationID != call.OperationID || intent.Provider != call.Provider ||
		intent.Executor != call.Executor || intent.BindingDigest != call.BindingDigest || !bytes.Equal(intent.Binding, call.Binding) ||
		saved.RunID != call.RunID || saved.StepKey != call.StepKey || saved.AttemptID != call.AttemptID ||
		saved.OperationID != call.OperationID || saved.BindingDigest != call.BindingDigest || saved.Provider != call.Provider ||
		saved.Executor != call.Executor || saved.Tool != contract.ToolRef(intent.Binding) {
		return controlReceipt(call), errors.New("outage stop requires the exact original launch and handle")
	}
	return d.control(ctx, call, true)
}

func controlReceipt(call contract.ControlCall) contract.ControlReceipt {
	return contract.ControlReceipt{
		RequestID: call.RequestID, RunID: call.RunID, AttemptID: call.AttemptID, OperationID: call.OperationID,
		Action: call.Action, Delivery: contract.NotDispatched, ObservedAt: time.Now().UTC(),
	}
}

func (d *Dispatcher) control(ctx context.Context, call contract.ControlCall, outage bool) (contract.ControlReceipt, error) {
	if !call.CleanupDeadline.IsZero() && call.Deadline.After(call.CleanupDeadline) {
		return controlReceipt(call), errors.New("control exceeds original cleanup budget")
	}
	if call.NormalStop && (outage || call.Action != contract.ActionStop || call.WaitFailure != "") {
		return controlReceipt(call), errors.New("invalid cooperative stop")
	}
	if (call.Action != contract.ActionInspect && call.Action != contract.ActionStop) ||
		call.RequestID == "" || call.RunID == "" || call.StepKey == "" || call.AttemptID == "" ||
		call.OperationID == "" || call.Handle == "" || call.Deadline.IsZero() {
		return controlReceipt(call), errors.New("original control requires a complete operation identity, handle and deadline")
	}
	ctx, cancel := context.WithDeadline(ctx, call.Deadline)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return controlReceipt(call), err
	}
	binding := Binding{Provider: call.Provider, Executor: call.Executor, Digest: call.BindingDigest}
	provider := d.providers[binding]
	controller := provider.Control
	if outage {
		controller = provider.OutageStop
	}
	if controller == nil {
		return controlReceipt(call), contract.ErrControlBindingUnavailable
	}
	if !outage {
		if d.validateControl == nil {
			return controlReceipt(call), errors.New("original operation control validator not configured")
		}
		if err := d.validateControl(ctx, call); err != nil {
			return controlReceipt(call), fmt.Errorf("verify original operation control: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return controlReceipt(call), err
	}
	result, err := controller.Control(ctx, call)
	if result.RequestID != call.RequestID || result.RunID != call.RunID || result.AttemptID != call.AttemptID ||
		result.OperationID != call.OperationID || result.Action != call.Action {
		receipt := controlReceipt(call)
		receipt.Delivery = contract.DispatchUnknown
		return receipt, errors.Join(errors.New("provider control receipt identity mismatch"), err)
	}
	return result, err
}
