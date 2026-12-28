package artifact

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// BoundUse identifies the committed, still-active consumer of an exact artifact.
type BoundUse struct {
	RunID       string
	StepKey     string
	AttemptID   string
	OperationID string
	Slot        string
	Ref         contract.Ref
	Kind        contract.Ref
}

// BoundUseReader resolves and checks a persisted original consumer.
type BoundUseReader interface {
	FindBoundUse(context.Context, BoundUse) (LifecycleRecord, error)
}

// OpenBound verifies bytes for an existing durable consumer. The normal
// retention deadline does not revoke the original active use.
func (l *Lifecycle) OpenBound(ctx context.Context, ledger BoundUseReader, use BoundUse) (io.ReadCloser, error) {
	if ledger == nil || use.RunID == "" || use.StepKey == "" || use.AttemptID == "" || use.OperationID == "" || use.Slot == "" ||
		!use.Ref.Valid() || !use.Kind.Valid() {
		return nil, errors.New("bound artifact read requires the original consumer, exact file version and expected kind")
	}
	if err := l.enter(ctx); err != nil {
		return nil, err
	}
	record, err := ledger.FindBoundUse(ctx, use)
	if err != nil {
		l.leave()
		return nil, fmt.Errorf("verify original artifact use: %w", err)
	}
	if record.Ref != use.Ref || record.Kind != use.Kind || record.State != Available {
		l.leave()
		return nil, ErrUnavailable
	}
	l.readers[use.Ref]++
	l.leave()
	body, err := l.openChecked(ctx, use.Ref, record.Body, Available)
	if err != nil {
		l.endRead(use.Ref)
		return nil, err
	}
	return &protectedReader{ReadCloser: body, release: func() { l.endRead(use.Ref) }}, nil
}
