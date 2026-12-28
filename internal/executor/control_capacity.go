package executor

import (
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Runtime records the cleanup deadline on required control calls. Dispatcher
// checks the exact ledger entry before forwarding. A reserved inspection is
// still read-only and shares the bounded stop slot, never a new start slot.
func controlCapacity(call contract.ControlCall, ordinary, reserved chan struct{}) (chan struct{}, error) {
	if call.Deadline.IsZero() || (!call.CleanupDeadline.IsZero() && call.Deadline.After(call.CleanupDeadline)) {
		return nil, errors.Join(ErrControlNotSent, errors.New("invalid control deadline"))
	}
	switch call.Action {
	case contract.ActionStop:
		return reserved, nil
	case contract.ActionInspect:
		if !call.CleanupDeadline.IsZero() {
			return reserved, nil
		}
		return ordinary, nil
	default:
		return nil, errors.Join(ErrControlNotSent, errors.New("expected inspect or stop"))
	}
}
