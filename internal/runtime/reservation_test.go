package runtime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

type heldStartReply struct {
	*executor.StartPool
	launched, reply, reap chan struct{}
}

func (h heldStartReply) Start(ctx context.Context, call contract.StartCall) (contract.StartReceipt, error) {
	receipt, err := h.StartPool.Start(ctx, call, func(context.Context) (executor.PreparedLaunch, error) {
		return func(context.Context) (executor.LaunchResult, error) {
			return executor.LaunchResult{Delivery: contract.Dispatched, Handle: "local", LocalDone: h.reap}, nil
		}, nil
	})
	if call.Intent.StepKey == "first" {
		close(h.launched)
		<-h.reply
	}
	return receipt, err
}

func TestReservationWithdrawalBeforeReply(t *testing.T) {
	pools, err := executor.NewStartPools(map[string]int{"tool": 2})
	if err != nil {
		t.Fatal(err)
	}
	provider := heldStartReply{pools["tool"], make(chan struct{}), make(chan struct{}), make(chan struct{})}
	defer close(provider.reap)
	unblock := sync.OnceFunc(func() { close(provider.reply) })
	defer unblock()
	deadline := time.Now().Add(3 * time.Second)
	gate := testStartGate(t, deadline, nil)
	ref := contract.Ref{ID: "tool", Version: "v1"}
	key := dispatch.Binding{Provider: ref, Executor: ref, Digest: "frozen-contract"}
	router, err := dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{key: {Start: provider}}, func(context.Context, contract.OperationIntent, contract.ExecutionCall) error { return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	ledger := &testExecutionLedger{receiptErr: errors.New("lost write acknowledgement")}
	d := RecordedDispatch{Router: router, Ledger: ledger}
	group := &contract.SlotGroup{Stage: "overlap", Leader: "first", Members: map[string]contract.Ref{"first": ref, "next": ref}}
	authorize := func(step, token string) contract.StartCall {
		intent := contract.OperationIntent{RunID: "run", StepKey: step, AttemptID: "attempt-" + step, OperationID: "op-" + step, Action: contract.ActionStart, Provider: ref, Executor: ref, BindingDigest: key.Digest, Deadline: deadline, SlotGroup: group}
		call, err := gate.AuthorizeReserved(ConfirmedIntent{operation: intent}, "request-"+step, time.Time{}, token)
		if err != nil {
			t.Fatal(err)
		}
		return call
	}
	owner := authorize("first", "")
	returned := make(chan DispatchOutcome, 1)
	go func() { out, _ := d.Start(t.Context(), owner); returned <- out }()
	select {
	case <-provider.launched:
	case <-time.After(time.Second):
		t.Fatal("missing launch")
	}
	wrong := owner
	wrong.Intent.BindingDigest = "other"
	if err := d.WithdrawReservation(gate, wrong, ""); err == nil {
		t.Fatal("wrong binding accepted")
	}
	if err := d.WithdrawReservation(gate, owner, ""); err != nil {
		t.Fatal(err)
	}
	// The first process is still alive. Its unused sibling capacity is free.
	probe := authorizeStart(t, gate, "probe", "request-probe", deadline, time.Time{})
	if receipt, err := router.Start(t.Context(), probe); err != nil || receipt.Delivery != contract.Dispatched {
		t.Fatalf("slot was not returned %v", err)
	}
	unblock()
	pending := <-returned
	if pending.Stored || pending.Reservation == "" {
		t.Fatal("missing late token")
	}
	ledger.receiptErr = nil
	confirmed, err := d.RetryReceipt(t.Context(), pending)
	if err != nil || !confirmed.Stored || confirmed.Reservation != pending.Reservation {
		t.Fatal("receipt retry changed reservation")
	}
	if err := d.WithdrawReservation(gate, owner, confirmed.Reservation); err != nil {
		t.Fatal(err)
	}
	if receipt, err := router.Start(t.Context(), authorize("next", confirmed.Reservation)); err == nil || receipt.Delivery != contract.NotDispatched {
		t.Fatal("late token redeemed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := router.Start(ctx, authorizeStart(t, gate, "extra", "request-extra", deadline, time.Time{})); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("withdrawal released active slot %v", err)
	}
}
