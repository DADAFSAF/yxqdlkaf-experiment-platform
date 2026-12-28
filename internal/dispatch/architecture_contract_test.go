package dispatch

import (
	"context"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"testing"
	"time"
)

func TestArchitectureControlIdentity(t *testing.T) {
	key := Binding{Provider: contract.Ref{ID: "original", Version: "v1"}, Executor: contract.Ref{ID: "process", Version: "v1"}, Digest: "frozen"}
	original := contract.ControlCall{RequestID: "inspect", RunID: "run", StepKey: "record", AttemptID: "attempt", OperationID: "op", Handle: "handle", Provider: key.Provider, Executor: key.Executor, BindingDigest: key.Digest, Action: contract.ActionInspect, Deadline: time.Now().Add(time.Minute)}
	calls := 0
	tool := outageControllerFixture(func(ctx context.Context, c contract.ControlCall) (contract.ControlReceipt, error) {
		calls++
		answer := controlReceipt(c)
		answer.Delivery = contract.Dispatched
		if calls == 2 {
			answer.OperationID = "another"
		}
		return answer, nil
	})
	d, err := New(map[Binding]ProviderBinding{key: {Control: tool}}, nil, func(context.Context, contract.ControlCall) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*contract.ControlCall){
		func(c *contract.ControlCall) { c.BindingDigest = "latest" },
		func(c *contract.ControlCall) { c.Provider.Version = "v2" },
		func(c *contract.ControlCall) { c.Executor.ID = "other" },
		func(c *contract.ControlCall) { c.Handle = "" },
	} {
		wrong := original
		change(&wrong)
		if _, err := d.Control(t.Context(), wrong); err == nil || calls != 0 {
			t.Fatalf("wrong binding reached controller: %+v", wrong)
		}
	}
	if got, err := d.Control(t.Context(), original); err != nil || calls != 1 || got.OperationID != original.OperationID {
		t.Fatalf("valid control: %+v %v", got, err)
	}
	if got, err := d.Control(t.Context(), original); err == nil || got.Delivery != contract.DispatchUnknown || calls != 2 {
		t.Fatalf("foreign receipt accepted: %+v %v", got, err)
	}
}
