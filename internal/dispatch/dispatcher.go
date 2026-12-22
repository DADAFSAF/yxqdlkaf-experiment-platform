// Package dispatch checks original bindings before transferring a start to a Provider.
package dispatch

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Starter translates a checked launch and calls its exact Executor binding.
type Starter interface {
	Start(context.Context, contract.StartCall) (contract.StartReceipt, error)
}

// Binding identifies one resolved executor and execution contract.
type Binding struct {
	Provider contract.Ref
	Executor contract.Ref
	Digest   string
}

// Dispatcher transfers launch requests through the registered Provider and
// validates current target and action authority before forwarding.
type Dispatcher struct {
	providers       map[Binding]ProviderBinding
	validate        func(context.Context, contract.OperationIntent, contract.ExecutionCall) error
	validateControl func(context.Context, contract.ControlCall) error
}

// New constructs the Dispatcher using exact implementation and contract keys.
func New(providers map[Binding]ProviderBinding, validate func(context.Context, contract.OperationIntent, contract.ExecutionCall) error, validateControl func(context.Context, contract.ControlCall) error) (*Dispatcher, error) {
	if len(providers) == 0 {
		return nil, errors.New("dispatcher requires registered providers")
	}
	for key, provider := range providers {
		if !key.Provider.Valid() || !key.Executor.Valid() || key.Digest == "" || (provider.Start == nil && provider.Control == nil) ||
			(provider.Start != nil && validate == nil) || (provider.Control != nil && validateControl == nil) ||
			(provider.OutageStop != nil && provider.Control == nil) {
			return nil, errors.New("incomplete dispatcher binding registration or validator")
		}
	}
	return &Dispatcher{providers: maps.Clone(providers), validate: validate, validateControl: validateControl}, nil
}

// Start forwards ordinary launch only. Existing-operation control uses a separate path.
func (d *Dispatcher) Start(ctx context.Context, call contract.StartCall) (contract.StartReceipt, error) {
	id := call.Identity()
	receipt := contract.StartReceipt{RequestID: id.RequestID, RunID: id.RunID, AttemptID: id.AttemptID,
		OperationID: id.OperationID, Delivery: contract.NotDispatched, ObservedAt: time.Now().UTC()}
	if call.Intent.Action != contract.ActionStart || call.Permit == nil {
		return receipt, errors.New("dispatcher requires original start and live authorization")
	}
	if err := call.Permit.Check(ctx, id); err != nil {
		return receipt, err
	}
	starter := d.providers[Binding{Provider: call.Intent.Provider, Executor: call.Intent.Executor, Digest: id.BindingDigest}].Start
	if starter == nil {
		return receipt, errors.New("original provider and executor contract not available")
	}
	if err := d.validate(ctx, call.Intent, call.ExecutionCall()); err != nil {
		return receipt, fmt.Errorf("verify original launch binding: %w", err)
	}
	if err := call.Permit.Check(ctx, id); err != nil {
		return receipt, err
	}
	result, err := starter.Start(ctx, call)
	if result.RequestID != id.RequestID || result.RunID != id.RunID || result.AttemptID != id.AttemptID || result.OperationID != id.OperationID {
		receipt.Delivery = contract.DispatchUnknown
		receipt.ObservedAt = time.Now().UTC()
		return receipt, errors.Join(errors.New("provider receipt identity mismatch"), err)
	}
	return result, err
}

// WithdrawReservation follows the owner binding without requesting launch or stop capacity.
func (d *Dispatcher) WithdrawReservation(call contract.StartCall, token string) error {
	id := call.Identity()
	group := call.Intent.SlotGroup
	owner, ok := call.Permit.(interface {
		ClosedFor(contract.StartIdentity) bool
	})
	if !ok || !owner.ClosedFor(id) || group == nil || group.Leader != id.StepKey || call.Intent.Action != contract.ActionStart {
		return errors.New("invalid reservation owner")
	}
	target, ok := d.providers[Binding{Provider: id.Provider, Executor: id.Executor, Digest: id.BindingDigest}].Start.(contract.ReservationController)
	if !ok {
		return errors.New("original reservation provider unavailable")
	}
	return target.WithdrawReservation(call, token)
}
