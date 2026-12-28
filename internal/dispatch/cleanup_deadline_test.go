package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestControlCannotExtendCleanup(t *testing.T) {
	key := Binding{Provider: contract.Ref{ID: "provider", Version: "v1"}, Executor: contract.Ref{ID: "executor", Version: "v1"}, Digest: "original"}
	forwarded := 0
	controller := outageControllerFixture(func(ctx context.Context, c contract.ControlCall) (contract.ControlReceipt, error) {
		forwarded++
		if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(c.CleanupDeadline) {
			t.Error("wrong effective deadline")
		}
		return controlReceipt(c), nil
	})
	d, err := New(map[Binding]ProviderBinding{key: {Control: controller}}, nil, func(context.Context, contract.ControlCall) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	end := time.Now().Add(time.Minute)
	c := contract.ControlCall{RunID: "r", StepKey: "s", AttemptID: "a", RequestID: "q", OperationID: "op", Handle: "h", Provider: key.Provider, Executor: key.Executor, BindingDigest: key.Digest, Action: contract.ActionInspect, CleanupDeadline: end, Deadline: end.Add(time.Second)}
	if reply, e := d.Control(t.Context(), c); e == nil || forwarded != 0 || reply.Delivery != contract.NotDispatched {
		t.Fatal("late call reached provider")
	}
	c.Deadline = end
	if _, e := d.Control(t.Context(), c); e != nil || forwarded != 1 {
		t.Fatalf("bounded call rejected: %v", e)
	}
}
