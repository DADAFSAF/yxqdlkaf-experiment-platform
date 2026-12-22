package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

func TestStartGateRevokesOnlyOriginalStep(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	gate := testStartGate(t, deadline, nil)
	a := authorizeStart(t, gate, "a", "request-a", deadline, time.Time{})
	b := authorizeStart(t, gate, "b", "request-b", deadline, time.Time{})
	gate.CloseStep("a")

	select {
	case <-a.Permit.Done():
	default:
		t.Fatal("withdrawn step did not wake its waiter")
	}
	if err := a.Permit.Claim(t.Context(), a.Identity()); !errors.Is(err, ErrLaunchClosed) {
		t.Fatalf("revoked start claim: %v", err)
	}
	if err := b.Permit.Claim(t.Context(), a.Identity()); !errors.Is(err, ErrLaunchIdentity) {
		t.Fatalf("substituted caller identity: %v", err)
	}
	if err := b.Permit.Claim(t.Context(), b.Identity()); err != nil {
		t.Fatal(err)
	}
	if err := b.Permit.Claim(t.Context(), b.Identity()); !errors.Is(err, ErrLaunchClaimed) {
		t.Fatalf("reused claimed permit: %v", err)
	}
	gate.Close()
	select {
	case <-b.Permit.Done():
	default:
		t.Fatal("run closure did not wake existing call")
	}
}

func TestConcurrentClaimsConsumeOneOperation(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	gate := testStartGate(t, deadline, nil)
	a := authorizeStart(t, gate, "a", "request-1", deadline, time.Time{})
	b := authorizeStart(t, gate, "a", "request-2", deadline, time.Time{})
	var passed atomic.Int32
	var wg sync.WaitGroup
	for _, call := range []contract.StartCall{a, b} {
		wg.Go(func() {
			if err := call.Permit.Claim(t.Context(), call.Identity()); err == nil {
				passed.Add(1)
			} else if !errors.Is(err, ErrLaunchClaimed) {
				t.Errorf("unexpected claim outcome: %v", err)
			}
		})
	}
	wg.Wait()
	if passed.Load() != 1 {
		t.Fatalf("claimed %d times, want once", passed.Load())
	}
}

func TestCloseAfterClaimPreventsNativeLaunch(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	gate := testStartGate(t, deadline, nil)
	call := authorizeStart(t, gate, "step", "request", deadline, time.Time{})
	if err := call.Permit.Claim(t.Context(), call.Identity()); err != nil {
		t.Fatal(err)
	}
	gate.Close()
	boundary := call.Permit.(contract.LaunchBoundary)
	err := boundary.LaunchAtBoundary(t.Context(), call.Identity(), func() error {
		t.Error("withdrawn permission entered the native launch")
		return nil
	})
	if !errors.Is(err, ErrLaunchClosed) {
		t.Fatalf("unexpected launch decision: %v", err)
	}
}

func TestDispatcherToExecutorChecksDeadlineAndRevocation(t *testing.T) {
	for _, name := range []string{"revoked during preparation", "evidence expired during preparation", "valid"} {
		t.Run(name, func(t *testing.T) {
			baseline := time.Now()
			now := baseline
			deadline := baseline.Add(time.Minute)
			evidenceUntil := baseline.Add(30 * time.Second)
			gate := testStartGate(t, deadline, func() time.Time { return now })
			call := authorizeStart(t, gate, "step", "request-1", deadline, evidenceUntil)
			launches := 0
			pool, err := executor.NewStartPool(1)
			if err != nil {
				t.Fatal(err)
			}
			router, err := dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{
				{Provider: call.Intent.Provider, Executor: call.Intent.Executor, Digest: call.Intent.BindingDigest}: {Start: testStarter(func(ctx context.Context, call contract.StartCall) (contract.StartReceipt, error) {
					return pool.Start(ctx, call, func(context.Context) (executor.PreparedLaunch, error) {
						if name == "revoked during preparation" {
							gate.Withdraw(call.RequestID)
						}
						if name == "evidence expired during preparation" {
							now = evidenceUntil
						}
						return func(context.Context) (executor.LaunchResult, error) {
							launches++
							return executor.LaunchResult{Delivery: contract.Dispatched, Handle: "original-handle"}, nil
						}, nil
					})
				})},
			}, func(context.Context, contract.OperationIntent, contract.ExecutionCall) error { return nil }, nil)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := router.Start(t.Context(), call)
			if name == "valid" {
				if err != nil || receipt.Delivery != contract.Dispatched || receipt.Handle == "" || launches != 1 {
					t.Fatalf("valid start: %+v, %v, calls %d", receipt, err, launches)
				}
			} else if err == nil || receipt.Delivery != contract.NotDispatched || launches != 0 {
				t.Fatalf("blocked start: %+v, %v, calls %d", receipt, err, launches)
			}
		})
	}
}

type testStarter func(context.Context, contract.StartCall) (contract.StartReceipt, error)

func (f testStarter) Start(ctx context.Context, call contract.StartCall) (contract.StartReceipt, error) {
	return f(ctx, call)
}

func testStartGate(t *testing.T, deadline time.Time, now func() time.Time) *StartGate {
	t.Helper()
	gate, err := NewStartGate("run", deadline, now)
	if err != nil {
		t.Fatal(err)
	}
	return gate
}

func authorizeStart(t *testing.T, gate *StartGate, step, id string, deadline, evidence time.Time) contract.StartCall {
	t.Helper()
	ref := contract.Ref{ID: "tool", Version: "v1"}
	call, err := gate.Authorize(ConfirmedIntent{operation: contract.OperationIntent{
		RunID: "run", StepKey: step, AttemptID: "attempt-" + step, OperationID: "op-" + step, Action: contract.ActionStart,
		Provider: ref, Executor: ref, BindingDigest: "frozen-contract", Deadline: deadline,
	}}, id, evidence)
	if err != nil {
		t.Fatal(err)
	}
	return call
}

func TestExecutorHoldsSlotUntilLocalProcessReaped(t *testing.T) {
	deadline := time.Now().Add(5 * time.Second)
	gate := testStartGate(t, deadline, nil)
	first := authorizeStart(t, gate, "first", "request-1", deadline, time.Time{})
	second := authorizeStart(t, gate, "second", "request-2", deadline, time.Time{})
	third := authorizeStart(t, gate, "third", "request-3", deadline, time.Time{})
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	localDone := make(chan struct{})
	receipt, err := pool.Start(t.Context(), first, func(context.Context) (executor.PreparedLaunch, error) {
		return func(context.Context) (executor.LaunchResult, error) {
			return executor.LaunchResult{Delivery: contract.Dispatched, Handle: "running", LocalDone: localDone}, nil
		}, nil
	})
	if err != nil || receipt.Delivery != contract.Dispatched {
		close(localDone)
		t.Fatalf("start first call: %v, %v", receipt, err)
	}
	var prepared atomic.Int32
	prepare := func(context.Context) (executor.PreparedLaunch, error) {
		prepared.Add(1)
		return func(context.Context) (executor.LaunchResult, error) {
			return executor.LaunchResult{Delivery: contract.Dispatched, Handle: "short"}, nil
		}, nil
	}
	gate.Withdraw(second.RequestID)
	blocked, err := pool.Start(t.Context(), second, prepare)
	if err == nil || blocked.Delivery != contract.NotDispatched || prepared.Load() != 0 {
		close(localDone)
		t.Fatalf("withdrawn waiter prepared or started: %v, %v", blocked, err)
	}
	close(localDone)
	receipt, err = pool.Start(t.Context(), third, prepare)
	if err != nil || receipt.Delivery != contract.Dispatched || prepared.Load() != 1 {
		t.Fatalf("reaped process did not release slot: %v, %v", receipt, err)
	}
}
