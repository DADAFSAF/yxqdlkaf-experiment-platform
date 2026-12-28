// Package provider maps original tool contracts to injected execution channels.
package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

// ProcessExecutor is the injected local-process execution channel.
type ProcessExecutor interface {
	ReleaseRecovered(executor.ProcessRef) error
	CleanRecovered(executor.ProcessRef) error
	Wait(context.Context, executor.ProcessRef) error
	ReleaseOutputs(executor.ProcessRef) error
	RetireAttempt(string, string)
	Start(context.Context, contract.StartCall, executor.ProcessSpec) (contract.StartReceipt, error)
	Control(context.Context, contract.ControlCall) (executor.ProcessSnapshot, contract.Delivery, error)
}

func recoveredRef(a contract.RecoveryAttempt) executor.ProcessRef {
	return executor.ProcessRef{RunID: a.RunID, AttemptID: a.AttemptID, OperationID: a.OperationID, Handle: a.Handle}
}

// ReleaseRecovered releases only the original empty group.
func (p *Process) ReleaseRecovered(a contract.RecoveryAttempt) error {
	return p.executor.ReleaseRecovered(recoveredRef(a))
}

// CleanRecovered removes the original workspace after publication and commit.
func (p *Process) CleanRecovered(a contract.RecoveryAttempt) error {
	return p.executor.CleanRecovered(recoveredRef(a))
}

// ProcessStrategy translates the versioned tool payload using the exact frozen
// executable contract. Strategy implementations must not execute tools.
type ProcessStrategy interface {
	Prepare(context.Context, contract.OperationIntent) (executor.ProcessSpec, error)
}

// Process binds a tool-specific strategy to the preselected local executor.
type Process struct {
	executor ProcessExecutor
	strategy ProcessStrategy
}

// NewProcess creates the native Provider. The strategy maps start parameters;
// control uses the original handle directly, even when a strategy is retired.
func NewProcess(executor ProcessExecutor, strategy ProcessStrategy) (*Process, error) {
	if executor == nil {
		return nil, errors.New("native provider requires a local process executor")
	}
	return &Process{executor: executor, strategy: strategy}, nil
}

// Start translates a validated operation and passes its identity and permit unchanged.
func (p *Process) Start(ctx context.Context, call contract.StartCall) (contract.StartReceipt, error) {
	if p.strategy == nil || call.Intent.Action != contract.ActionStart || call.Permit == nil {
		return call.RefusedAt(time.Now()), errors.New("native provider is unavailable for this start")
	}
	if err := ctx.Err(); err != nil {
		return call.RefusedAt(time.Now()), err
	}
	spec, err := p.strategy.Prepare(ctx, call.Intent)
	if err != nil {
		return call.RefusedAt(time.Now()), fmt.Errorf("translate native tool parameters: %w", err)
	}
	reply, err := p.executor.Start(ctx, call, spec)
	if reply.Delivery == contract.Dispatched && reply.Handle != "" {
		reply.Process = &processSession{owner: p.executor, ref: executor.ProcessRef{
			RunID: call.Intent.RunID, AttemptID: call.Intent.AttemptID, OperationID: call.Intent.OperationID, Handle: reply.Handle,
		}}
	}
	return reply, err
}

type processSession struct {
	owner ProcessExecutor
	ref   executor.ProcessRef
}

func (s *processSession) Wait(ctx context.Context) error { return s.owner.Wait(ctx, s.ref) }
func (s *processSession) ReleaseOutputs() error          { return s.owner.ReleaseOutputs(s.ref) }
func (s *processSession) Retire()                        { s.owner.RetireAttempt(s.ref.RunID, s.ref.AttemptID) }

// Control queries or stops the original handle without consulting current tool defaults.
func (p *Process) Control(ctx context.Context, call contract.ControlCall) (contract.ControlReceipt, error) {
	receipt := contract.ControlReceipt{
		RequestID: call.RequestID, RunID: call.RunID, AttemptID: call.AttemptID, OperationID: call.OperationID,
		Action: call.Action, Delivery: contract.NotDispatched,
	}
	if call.Action != contract.ActionInspect && call.Action != contract.ActionStop {
		receipt.ObservedAt = time.Now().UTC()
		return receipt, errors.New("native provider control requires inspect or stop")
	}
	ref := executor.ProcessRef{
		RunID: call.RunID, AttemptID: call.AttemptID, OperationID: call.OperationID, Handle: call.Handle,
	}
	var state executor.ProcessSnapshot
	var delivery contract.Delivery
	var err error
	if call.NormalStop {
		cooperative, ok := p.executor.(interface {
			RequestFinish(context.Context, executor.ProcessRef) (executor.ProcessSnapshot, contract.Delivery, error)
		})
		if !ok || call.Action != contract.ActionStop {
			receipt.ObservedAt = time.Now().UTC()
			return receipt, errors.New("cooperative process stop unavailable")
		}
		state, delivery, err = cooperative.RequestFinish(ctx, ref)
	} else {
		state, delivery, err = p.executor.Control(ctx, call)
	}
	receipt.Delivery = delivery
	receipt.ObservedAt = time.Now().UTC()
	if state.Ref != (executor.ProcessRef{}) {
		if state.Ref != ref || state.Reaped && !state.Exited {
			receipt.Delivery = contract.DispatchUnknown
			return receipt, errors.Join(errors.New("native executor returned conflicting process facts"), err)
		}
		receipt.Snapshot = &contract.OperationSnapshot{
			OutputPresent: state.OutputPresent, Exited: state.Exited, Reclaimed: state.Reaped, CleanupPending: state.Exited && !state.Reaped,
		}
		if state.Reaped && state.Exited && errors.Is(state.ExitError, contract.ErrImageUnavailable) {
			receipt.Snapshot.ToolFailure = contract.MissingImage
		}
		if state.Exited && !state.ExitCodeUnknown {
			code := state.ExitCode
			receipt.Snapshot.ExitCode = &code
		}
	}
	return receipt, err
}

func (p *Process) WithdrawReservation(call contract.StartCall, token string) error {
	target, ok := p.executor.(contract.ReservationController)
	if !ok {
		return errors.New("executor does not support reservation withdrawal")
	}
	return target.WithdrawReservation(call, token)
}
