package dispatch

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestOutageStopUsesOnlyOriginalCommittedOperation(t *testing.T) {
	provider := contract.Ref{ID: "native-tool", Version: "v1"}
	executor := contract.Ref{ID: "local-process", Version: "v1"}
	binding := Binding{Provider: provider, Executor: executor, Digest: "digest"}
	delivered := 0
	controller := outageControllerFixture(func(_ context.Context, call contract.ControlCall) (contract.ControlReceipt, error) {
		delivered++
		receipt := controlReceipt(call)
		receipt.Delivery = contract.Dispatched
		receipt.Snapshot = &contract.OperationSnapshot{Exited: true, Reclaimed: true}
		return receipt, nil
	})
	router, err := New(map[Binding]ProviderBinding{binding: {Control: controller, OutageStop: controller}}, nil,
		func(context.Context, contract.ControlCall) error { return errors.New("storage unavailable") })
	if err != nil {
		t.Fatal(err)
	}
	intent := contract.OperationIntent{RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "operation",
		Provider: provider, Executor: executor, BindingDigest: binding.Digest, Action: contract.ActionStart, Binding: []byte(`{"target":"frozen"}`)}
	call := contract.ControlCall{RequestID: "stop", RunID: intent.RunID, StepKey: intent.StepKey, AttemptID: intent.AttemptID,
		OperationID: intent.OperationID, Action: contract.ActionStop, Provider: provider, Executor: executor, BindingDigest: binding.Digest,
		Handle: "original-handle", Binding: intent.Binding, Deadline: time.Now().Add(time.Minute)}
	start := call.ExecutionCall()
	start.Action, start.RequestID, start.Handle = contract.ActionStart, "start", ""
	original := contract.ReceiptFact{Call: start, ResultID: "returned", Delivery: contract.Dispatched, StartHandle: call.Handle, ObservedAt: time.Now()}
	tampered := call
	tampered.Handle = "foreign-handle"
	if _, err := router.StopDuringOutage(t.Context(), tampered, intent, original); err == nil {
		t.Fatal("outage stop accepted a substituted handle")
	}
	tampered = call
	tampered.Binding = []byte(`{"target":"other"}`)
	if _, err := router.StopDuringOutage(t.Context(), tampered, intent, original); err == nil {
		t.Fatal("outage stop accepted a substituted binding")
	}
	if _, err := router.Control(t.Context(), call); err == nil || delivered != 0 {
		t.Fatalf("ordinary control bypassed storage: delivered=%d, err=%v", delivered, err)
	}
	receipt, err := router.StopDuringOutage(t.Context(), call, intent, original)
	if err != nil || delivered != 1 || receipt.Snapshot == nil || !receipt.Snapshot.Reclaimed {
		t.Fatalf("original stop did not reach its controller: %+v, %v", receipt, err)
	}
}

type outageControllerFixture func(context.Context, contract.ControlCall) (contract.ControlReceipt, error)

func (f outageControllerFixture) Control(ctx context.Context, call contract.ControlCall) (contract.ControlReceipt, error) {
	return f(ctx, call)
}
