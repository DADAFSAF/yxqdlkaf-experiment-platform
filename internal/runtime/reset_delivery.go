package runtime

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// ResetHandoff routes the independent cleanup operation, never an ordinary
// scenario step. An accepted reset still requires later result reconciliation.
type ResetHandoff struct {
	// ObserveTarget is a read-only attestation, never a substitute receipt.
	ObserveTarget func(context.Context, planner.Snapshot, contract.OperationIntent, contract.ResetClearance) (contract.ResetClearance, error)
	Runs          persistence.Runs
	Inspector     func(planner.Snapshot, string, contract.ControlCall) (ExecutionRouter, error)
	Router        func(planner.Snapshot, string, contract.OperationIntent, persistence.ResetLedger) (ExecutionRouter, error)
}

func (h *ResetHandoff) send(ctx context.Context, s *ResetStage, b persistence.ResetPreparation, plan planner.Snapshot) error {
	if h.Router == nil || h.Runs.DB == nil || s.VerifySite == nil {
		return persistence.ErrResetPending
	}
	op, ledger, err := h.Runs.ResetLaunch(ctx, b, plan)
	if err != nil {
		return err
	}
	reset, err := h.launch(ctx, s, b, plan, op, ledger, "reset")
	if err != nil {
		return err
	}
	original := machineQuery(reset, op.Binding)
	mount, guard, err := h.Runs.ResetInspector(original, "reset").StoreMountCheck(ctx, plan, recordingID(), recordingID())
	if err != nil {
		return err
	}
	_, err = h.launch(ctx, s, b, plan, mount, guard, "check_mount")
	return err
}

func (h *ResetHandoff) launch(ctx context.Context, s *ResetStage, b persistence.ResetPreparation, plan planner.Snapshot, op contract.OperationIntent, ledger persistence.ResetLedger, action string) (contract.RecoveryAttempt, error) {
	var zero contract.RecoveryAttempt
	router, err := h.Router(plan, action, op, ledger)
	if err != nil {
		return zero, err
	}
	d := RecordedDispatch{Ledger: ledger, Router: router}
	ctx, cancel := context.WithDeadline(ctx, op.Deadline)
	defer cancel()
	call := contract.StartCall{RequestID: recordingID(), Intent: op}
	audit := call.ExecutionCall()
	call.Permit = &resetPermit{ctx: ctx, id: call.Identity(), verify: func(ctx context.Context) error {
		if err := s.confirm(ctx, op.RunID, b.AttemptID, b.OperationID, b.Summary.Ref); err != nil {
			return err
		}
		start := time.Now().UTC().Truncate(time.Microsecond)
		live, err := s.VerifySite(ctx, op.RunID, plan, b.Source)
		if err != nil {
			return err
		}
		c := b.Clearance
		if live.RunID != c.RunID || live.PlanDigest != c.PlanDigest || live.BindingSHA256 != c.BindingSHA256 || live.Proof != c.Proof ||
			live.CheckedAt.Before(start) || live.CheckedAt.After(time.Now()) || live.ValidUntil.Before(op.Deadline) {
			return persistence.ErrResetPending
		}
		return ledger.CheckPending(ctx, audit)
	}}
	out, err := d.Start(ctx, call)
	if !out.Stored && out.Fact.ResultID != "" {
		// A timeout can also expire the original write context. Only the
		// immutable returned fact is retryable, never the HTTP submission.
		save, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		out, err = d.RetryReceipt(save, out)
	}
	if out.Stored && action == "check_mount" && out.Fact.Delivery == contract.DispatchUnknown && out.Fact.StartHandle == "" && h.ObserveTarget != nil {
		proof, observeErr := h.ObserveTarget(ctx, plan, op, b.Clearance)
		if observeErr == nil {
			if proof.PlanDigest != plan.Digest || proof.BindingSHA256 != b.Clearance.BindingSHA256 || proof.Proof == b.Clearance.Proof {
				observeErr = persistence.ErrReceiptConflict
			} else {
				observeErr = ledger.ObserveUnconfirmedMount(ctx, out.Fact, proof)
			}
		}
		return zero, errors.Join(persistence.ErrResetPending, err, observeErr)
	}
	if !out.Stored || out.Fact.Delivery != contract.Dispatched || out.Fact.StartHandle == "" {
		return zero, errors.Join(persistence.ErrResetPending, err)
	}
	attempts, readErr := s.Store.RecoveryAttempts(ctx, op.RunID)
	if readErr != nil {
		return zero, errors.Join(err, readErr)
	}
	for _, a := range attempts {
		if a.OperationType == action && a.AttemptID == op.AttemptID && a.OperationID == op.OperationID &&
			a.BindingDigest == op.BindingDigest && recordedHandle(a) && a.Handle == out.Fact.StartHandle {
			if err != nil {
				return zero, err
			}
			return a, h.inspect(ctx, plan, a, true)
		}
	}
	return zero, errors.Join(err, persistence.ErrReceiptConflict)
}

// resetPermit cannot be shared with the producer, a retry, or a second
// connection. Recheck the site after queueing and again after connecting.
type resetPermit struct {
	ctx                        context.Context
	id                         contract.StartIdentity
	verify                     func(context.Context) error
	consumed, claimed, entered atomic.Bool
}

func (p *resetPermit) Done() <-chan struct{} { return p.ctx.Done() }
func (p *resetPermit) Deadline() time.Time   { return p.id.Deadline }
func (p *resetPermit) Check(ctx context.Context, id contract.StartIdentity) error {
	if id != p.id || p.verify == nil || !time.Now().Before(id.Deadline) {
		return persistence.ErrResetPending
	}
	return errors.Join(ctx.Err(), p.ctx.Err())
}
func (p *resetPermit) Claim(ctx context.Context, id contract.StartIdentity) error {
	if err := p.Check(ctx, id); err != nil {
		return err
	}
	if !p.consumed.CompareAndSwap(false, true) {
		return persistence.ErrResetPending
	}
	if err := p.verify(ctx); err != nil {
		return err
	}
	if err := p.Check(ctx, id); err != nil {
		return err
	}
	p.claimed.Store(true)
	return nil
}
func (p *resetPermit) LaunchAtBoundary(ctx context.Context, id contract.StartIdentity, enter func() error) error {
	if err := p.Check(ctx, id); err != nil {
		return err
	}
	if !p.claimed.Load() || enter == nil || !p.entered.CompareAndSwap(false, true) {
		return persistence.ErrResetPending
	}
	if err := p.verify(ctx); err != nil {
		return err
	}
	if err := p.Check(ctx, id); err != nil {
		return err
	}
	return enter()
}
