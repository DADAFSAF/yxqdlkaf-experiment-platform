// Package runtime coordinates durable execution handoffs for the proving ground.
package runtime

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// IntentStore attaches the original start intent and exact input uses to its Attempt.
type IntentStore interface {
	StoreIntent(context.Context, contract.OperationIntent, []artifact.ProtectedInput) error
	ConfirmIntent(context.Context, contract.OperationIntent, []artifact.ProtectedInput) error
}

// IntentHandoff coordinates the local protection and committed-use handoff.
// It is specific to the original live call and must not be reconstructed to
// replay an existing operation during recovery.
type IntentHandoff struct {
	mu                   sync.Mutex
	store                IntentStore
	intent               contract.OperationIntent
	protection           *artifact.InputProtection
	started              bool
	awaitingConfirmation bool
}

// PrepareIntent acquires temporary protection for all actual file inputs.
// Runtime must have already verified output provenance and selected the original
// frozen binding before constructing the handoff.
func PrepareIntent(ctx context.Context, lifecycle *artifact.Lifecycle, store IntentStore, intent contract.OperationIntent, inputs map[string]contract.Ref) (*IntentHandoff, error) {
	if lifecycle == nil || store == nil {
		return nil, errors.New("execution handoff requires artifact lifecycle and intent storage")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !intent.Deadline.After(time.Now()) {
		return nil, context.DeadlineExceeded
	}
	protected, err := lifecycle.ProtectInputs(ctx, inputs)
	if err != nil {
		return nil, err
	}
	intent.Binding = append(intent.Binding[:0:0], intent.Binding...)
	intent.Payload = append(intent.Payload[:0:0], intent.Payload...)
	// Keep the original per-side budget stable across an uncertain commit.
	if intent.ModelReservation != nil {
		reservation := *intent.ModelReservation
		intent.ModelReservation = &reservation
	}
	if intent.SlotGroup != nil {
		group := *intent.SlotGroup
		group.Members = maps.Clone(group.Members)
		intent.SlotGroup = &group
	}
	return &IntentHandoff{store: store, intent: intent, protection: protected}, nil
}

// Persist attempts the write exactly once. A definite failure removes temporary
// protection. An unknown commit keeps it and must go through Confirm.
func (h *IntentHandoff) Persist(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.started {
		return errors.New("execution intent write already attempted")
	}
	h.started = true
	if err := ctx.Err(); err != nil {
		h.protection.Release()
		return err
	}
	if !h.intent.Deadline.After(time.Now()) {
		h.protection.Release()
		return context.DeadlineExceeded
	}
	err := h.store.StoreIntent(ctx, h.intent, h.protection.Inputs())
	h.awaitingConfirmation = err == nil || errors.Is(err, contract.ErrIntentCommitUnknown)
	if !h.awaitingConfirmation {
		h.protection.Release()
	}
	return err
}

// Discard releases the temporary protection for a handoff that never attempted
// persistence. It cannot discard a write whose result is pending.
func (h *IntentHandoff) Discard() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.started {
		return errors.New("cannot discard an attempted execution intent")
	}
	h.started = true
	h.protection.Release()
	return nil
}

// ConfirmedIntent identifies a start intent whose exact input uses have been
// seen in committed storage during the original live handoff.
type ConfirmedIntent struct {
	operation contract.OperationIntent
	// Optional live dependency captured before the intent went to storage.
	dependencyLost <-chan struct{}
}

// OperationID returns the persisted operation identity.
func (c ConfirmedIntent) OperationID() string { return c.operation.OperationID }

// Confirm returns the original intent once the exact persistent uses are
// observed and the deadline is still valid. The caller must still acquire
// the regular, one-use runtime launch permit before external execution.
func (h *IntentHandoff) Confirm(ctx context.Context) (ConfirmedIntent, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.awaitingConfirmation {
		return ConfirmedIntent{}, errors.New("execution intent is not pending confirmation")
	}
	err := h.protection.Confirm(ctx, func(ctx context.Context, inputs []artifact.ProtectedInput) error {
		return h.store.ConfirmIntent(ctx, h.intent, inputs)
	})
	if err != nil {
		return ConfirmedIntent{}, err
	}
	h.awaitingConfirmation = false
	if err := ctx.Err(); err != nil {
		return ConfirmedIntent{}, err
	}
	if !h.intent.Deadline.After(time.Now()) {
		return ConfirmedIntent{}, context.DeadlineExceeded
	}
	return ConfirmedIntent{operation: h.intent}, nil
}
