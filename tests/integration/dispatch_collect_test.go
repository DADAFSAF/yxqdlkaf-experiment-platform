package integration_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
)

type collectionGuard struct {
	original contract.CollectCall
	calls    int
}

func (g *collectionGuard) ValidateCollection(_ context.Context, c contract.CollectCall) error {
	if c != g.original || g.calls != 0 {
		return errors.New("not the committed operation")
	}
	return nil
}
func (g *collectionGuard) ReadWindow(context.Context, contract.CollectCall) (contract.Observation, error) {
	g.calls++
	return contract.Observation{}, nil
}
func TestCollectOnlyOriginalBindingAndAttempt(t *testing.T) {
	now := time.Now()
	b := contract.ObservationBinding{Source: contract.Ref{ID: "counter", Version: "v1"}, BudgetMS: 2000}
	c := contract.CollectCall{Action: contract.ActionCollect, Binding: b, Run: "run", Step: "step", Attempt: "attempt", Original: "load", ID: "operation", Request: "request", Start: now.Add(-time.Second), End: now, Deadline: now.Add(time.Second)}
	g := &collectionGuard{original: c}
	routes := map[contract.ObservationBinding]dispatch.Observer{b: g}
	d := dispatch.Dispatcher{}.WithObservers(g, routes)
	wrong := c
	wrong.Binding.Source.ID = "load"
	routes[wrong.Binding] = g
	other := c
	other.Attempt = "another-run"
	for _, bad := range []contract.CollectCall{wrong, other} {
		if _, err := d.Collect(context.Background(), bad); err == nil || g.calls != 0 {
			t.Fatal("foreign observation forwarded")
		}
	}
	if _, err := d.Collect(context.Background(), c); err != nil || g.calls != 1 {
		t.Fatal("missing original read", err)
	}
	if _, err := d.Collect(context.Background(), c); err == nil || g.calls != 1 {
		t.Fatal("duplicate read")
	}
}
