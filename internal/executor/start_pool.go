// Package executor applies local capacity and launch permission to prepared tools.
package executor

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// PreparedLaunch is provided after checking the actual tool and execution target.
// Launch must use ctx to check the send boundary without giving ctx ownership of
// a long-lived process. LocalDone closes after a local process is reaped.
type PreparedLaunch func(ctx context.Context) (LaunchResult, error)

// LaunchResult reports external acceptance and any continuing local slot usage.
type LaunchResult struct {
	Delivery  contract.Delivery
	Handle    string
	LocalDone <-chan struct{}
}

// Start prepares a launch while occupying a local slot and claims permission at
// the external boundary. The same slot remains occupied until local work ends.
func (p *StartPool) Start(ctx context.Context, call contract.StartCall, prepare func(context.Context) (PreparedLaunch, error)) (receipt contract.StartReceipt, err error) {
	id := call.Identity()
	receipt = contract.StartReceipt{RequestID: id.RequestID, RunID: id.RunID, AttemptID: id.AttemptID,
		OperationID: id.OperationID, Delivery: contract.NotDispatched}
	defer func() { receipt.ObservedAt = time.Now().UTC() }()

	if call.Permit == nil || prepare == nil {
		return receipt, errors.New("executor requires a permit and a launch preparer")
	}
	ctx, cancel := context.WithDeadline(ctx, call.Permit.Deadline())
	defer cancel()
	receipt.Timing.WaitingAt = time.Now().UTC()
	receipt.Reservation, err = p.acquire(ctx, call)
	if err != nil {
		return receipt, err
	}
	receipt.Timing.AcquiredAt = time.Now().UTC()
	owned := true
	defer func() {
		if receipt.Reservation != "" && (err != nil || receipt.Delivery != contract.Dispatched) {
			err = errors.Join(err, p.withdraw(id, receipt.Reservation))
			receipt.Reservation = ""
		}
	}()
	defer func() {
		if owned {
			p.release()
		}
	}()

	if err := call.Permit.Check(ctx, id); err != nil {
		return receipt, err
	}
	launch, err := prepare(ctx)
	if err != nil {
		return receipt, err
	}
	if launch == nil {
		return receipt, errors.New("executor prepared no launch")
	}
	if err := call.Permit.Claim(ctx, id); err != nil {
		return receipt, err
	}
	receipt.Timing.ClaimedAt = time.Now().UTC()
	select {
	case <-call.Permit.Done():
		return receipt, errors.New("executor launch withdrawn before send")
	case <-ctx.Done():
		return receipt, ctx.Err()
	default:
	}
	result, err := launch(ctx)
	switch {
	case result.Delivery == contract.Dispatched && result.Handle != "":
		receipt.Delivery, receipt.Handle = result.Delivery, result.Handle
	case result.Delivery == contract.NotDispatched && result.Handle == "" && result.LocalDone == nil:
		receipt.Delivery = contract.NotDispatched
	default:
		receipt.Delivery = contract.DispatchUnknown
	}
	if result.LocalDone != nil {
		owned = false
		p.trackLocal(id, receipt.Reservation, result.LocalDone)
	} else if receipt.Reservation != "" && receipt.Delivery == contract.Dispatched {
		// Keep the external receipt for reconciliation, but never publish
		// overlap capacity without a local lifetime to release it.
		err = errors.Join(err, errors.New("overlap leader has no local completion signal"))
	}
	return receipt, err
}
