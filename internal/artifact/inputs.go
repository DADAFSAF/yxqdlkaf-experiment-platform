package artifact

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// ProtectedInput is a slot bound to the exact immutable body version.
type ProtectedInput struct {
	Slot string       `json:"slot"`
	Ref  contract.Ref `json:"ref"`
	Body Body         `json:"body"`
}

// InputProtection holds an entire set of versions until their durable use is
// confirmed or the caller knows that the operation was not committed.
type InputProtection struct {
	lifecycle *Lifecycle
	inputs    []ProtectedInput
	once      sync.Once
}

// ProtectInputs checks all required versions before reserving any. The returned
// protection prevents cleanup until it is released, even if a deadline passes.
func (l *Lifecycle) ProtectInputs(ctx context.Context, requested map[string]contract.Ref) (*InputProtection, error) {
	if err := l.enter(ctx); err != nil {
		return nil, err
	}
	slots := make([]string, 0, len(requested))
	for slot := range requested {
		slots = append(slots, slot)
	}
	slices.Sort(slots)
	inputs := make([]ProtectedInput, 0, len(slots))
	for _, slot := range slots {
		ref := requested[slot]
		if slot == "" || !ref.Valid() {
			l.leave()
			return nil, fmt.Errorf("invalid artifact slot or reference (%s)", slot)
		}
		record, err := l.index.FindLifecycle(ctx, ref)
		if err != nil {
			l.leave()
			return nil, fmt.Errorf("read input slot %q: %w", slot, err)
		}
		if record.ExpiredForNewUse {
			l.leave()
			return nil, fmt.Errorf("input slot %q: %w", slot, ErrPastRetention)
		}
		if record.Ref != ref || record.State != Available || !record.Available {
			l.leave()
			return nil, fmt.Errorf("input slot %q: %w", slot, ErrUnavailable)
		}
		inputs = append(inputs, ProtectedInput{Slot: slot, Ref: ref, Body: record.Body})
	}
	for _, input := range inputs {
		l.readers[input.Ref]++
	}
	l.leave()

	result := &InputProtection{lifecycle: l, inputs: inputs}
	for _, input := range result.inputs {
		reader, err := l.openChecked(ctx, input.Ref, input.Body, Available)
		if err != nil {
			result.Release()
			return nil, fmt.Errorf("verify input slot %q: %w", input.Slot, err)
		}
		if err := reader.Close(); err != nil {
			result.Release()
			return nil, fmt.Errorf("close input slot %q: %w", input.Slot, err)
		}
	}
	return result, nil
}

// Inputs returns a detached copy of the exact file bindings.
func (p *InputProtection) Inputs() []ProtectedInput { return slices.Clone(p.inputs) }

// Release relinquishes temporary protection after a definitive rollback or
// confirmation that the exact durable uses are present.
func (p *InputProtection) Release() {
	p.once.Do(func() {
		for _, input := range p.inputs {
			p.lifecycle.endRead(input.Ref)
		}
	})
}

// Confirm checks durable protection for the original operation before freeing
// temporary protection. Errors intentionally keep every input protected.
func (p *InputProtection) Confirm(ctx context.Context, confirm func(context.Context, []ProtectedInput) error) error {
	if confirm == nil {
		return errors.New("confirm inputs requires a durable use verifier")
	}
	if err := confirm(ctx, p.Inputs()); err != nil {
		return err
	}
	p.Release()
	return nil
}
