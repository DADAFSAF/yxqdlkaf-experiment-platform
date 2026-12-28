package dispatch

import (
	"context"
	"errors"
	"maps"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type Observer interface {
	ReadWindow(context.Context, contract.CollectCall) (contract.Observation, error)
}

type CollectionLedger interface {
	ValidateCollection(context.Context, contract.CollectCall) error
}

// WithObservers creates a new, sealed routing table at assembly time.
func (d Dispatcher) WithObservers(ledger CollectionLedger, routes map[contract.ObservationBinding]Observer) *Dispatcher {
	d.collectionLedger = ledger
	d.observers = maps.Clone(routes)
	return &d
}

func (d *Dispatcher) Collect(ctx context.Context, c contract.CollectCall) (contract.CollectReceipt, error) {
	out := contract.CollectReceipt{ID: c.ID, Request: c.Request}
	reader := d.observers[c.Binding]
	if reader == nil || d.collectionLedger == nil || c.Action != contract.ActionCollect || c.Request == "" || c.ID == "" || c.ID == c.Original || c.Request == c.ID || c.Original == "" || !c.End.After(c.Start) || !c.Deadline.After(time.Now()) || time.Until(c.Deadline) > time.Duration(c.Binding.BudgetMS)*time.Millisecond {
		return out, errors.New("invalid observation route or budget")
	}
	ctx, cancel := context.WithDeadline(ctx, c.Deadline)
	defer cancel()
	if err := d.collectionLedger.ValidateCollection(ctx, c); err != nil {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	evidence, err := reader.ReadWindow(ctx, c)
	if err != nil {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	out.Read = true
	out.Observation = &evidence
	return out, nil
}
