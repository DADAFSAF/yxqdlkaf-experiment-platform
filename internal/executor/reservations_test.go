package executor

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type slotPermit struct {
	harnessTestPermit
	done chan struct{}
}

func (p slotPermit) Done() <-chan struct{} { return p.done }

func reservationCalls(t *testing.T) (*StartPool, *StartPool, contract.StartCall, contract.StartCall) {
	t.Helper()
	pools, err := NewStartPools(map[string]int{"native": 1, "http": 1})
	if err != nil {
		t.Fatal(err)
	}
	g := &contract.SlotGroup{Stage: "load", Leader: "one", Members: map[string]contract.Ref{"one": {ID: "native", Version: "v1"}, "two": {ID: "http", Version: "v1"}}}
	call := func(step string) contract.StartCall {
		return contract.StartCall{Permit: slotPermit{harnessTestPermit{time.Now().Add(time.Minute)}, make(chan struct{})}, RequestID: step, Intent: contract.OperationIntent{SlotGroup: g, StepKey: step, RunID: "run", Executor: g.Members[step]}}
	}
	return pools["native"], pools["http"], call("one"), call("two")
}

func TestReservationAllOrNothing(t *testing.T) {
	a, b, owner, child := reservationCalls(t)
	ordinary := child
	ordinary.Intent.SlotGroup = nil
	if _, err := b.acquire(t.Context(), ordinary); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := a.acquire(ctx, owner); !errors.Is(err, context.DeadlineExceeded) || a.used != 0 || b.used != 1 {
		t.Fatalf("partial allocation %v", err)
	}
	b.release()
	token, err := a.acquire(t.Context(), owner)
	if err != nil || token == "" || a.used != 1 || b.used != 1 {
		t.Fatal("group not allocated")
	}
	child.Reservation = token
	other := child
	other.Intent.RunID = "other"
	if _, err := b.acquire(t.Context(), other); err == nil {
		t.Fatal("other run redeemed slot")
	}
	_, fresh, _, _ := reservationCalls(t)
	if _, err := fresh.acquire(t.Context(), child); err == nil {
		t.Fatal("old token survived restart")
	}
	close(owner.Permit.(slotPermit).done)
	if err := a.WithdrawReservation(owner, "wrong"); err == nil || b.used != 1 {
		t.Fatal("mismatched token was accepted")
	}
	if err := a.WithdrawReservation(owner, ""); err != nil || a.used != 1 || b.used != 0 {
		t.Fatal("withdrawal before token return")
	}
	if _, err := b.acquire(t.Context(), child); err == nil {
		t.Fatal("late redemption")
	}
	if _, err := b.acquire(t.Context(), ordinary); err != nil {
		t.Fatal(err)
	}
	if err := a.WithdrawReservation(owner, token); err != nil || b.used != 1 {
		t.Fatal("repeat released unrelated slot")
	}
	b.release()
	a.release()
}

func TestReservationWithdrawalRace(t *testing.T) {
	for range 100 {
		a, b, owner, child := reservationCalls(t)
		token, err := a.acquire(t.Context(), owner)
		if err != nil {
			t.Fatal(err)
		}
		child.Reservation = token
		close(owner.Permit.(slotPermit).done)
		var wg sync.WaitGroup
		var withdrawn, redeemed error
		wg.Go(func() { withdrawn = a.WithdrawReservation(owner, token) })
		wg.Go(func() { _, redeemed = b.acquire(t.Context(), child) })
		wg.Wait()
		if withdrawn != nil || a.used != 1 || len(a.set.groups) != 0 {
			t.Fatal("invalid owner state")
		}
		if redeemed == nil {
			if b.used != 1 {
				t.Fatal("redeemed slot released early")
			}
			b.release()
		}
		if b.used != 0 {
			t.Fatal("pending slot leaked")
		}
		a.release()
	}
}

func TestReservationWithdrawBeforeCreation(t *testing.T) {
	a, b, owner, child := reservationCalls(t)
	child.Intent.SlotGroup = nil
	if _, err := b.acquire(t.Context(), child); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := a.acquire(t.Context(), owner); done <- err }()
	close(owner.Permit.(slotPermit).done)
	if err := a.WithdrawReservation(owner, ""); err != nil {
		t.Fatal(err)
	}
	b.release()
	select {
	case err := <-done:
		if err == nil || a.used != 0 || b.used != 0 {
			t.Fatal("late reservation")
		}
	case <-time.After(time.Second):
		t.Fatal("waiter not woken")
	}
}

func TestReservationRedeemOnceAndPrepareFailure(t *testing.T) {
	a, b, owner, child := reservationCalls(t)
	failed := errors.New("artifact missing")
	receipt, err := a.Start(t.Context(), owner, func(context.Context) (PreparedLaunch, error) { return nil, failed })
	if !errors.Is(err, failed) || receipt.Reservation != "" || a.used != 0 || b.used != 0 || len(a.set.groups) != 0 {
		t.Fatal("failed preparation leaked capacity")
	}
	owner.RequestID = "replacement"
	token, err := a.acquire(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	child.Reservation = token
	if _, err := b.acquire(t.Context(), child); err != nil {
		t.Fatal(err)
	}
	if _, err := b.acquire(t.Context(), child); err == nil {
		t.Fatal("redeemed twice")
	}
	close(owner.Permit.(slotPermit).done)
	if err := a.WithdrawReservation(owner, token); err != nil || b.used != 1 {
		t.Fatal("withdrawal affected redeemed slot")
	}
	b.release()
	a.release()
}

func TestReservationLeaderReaped(t *testing.T) {
	for _, mode := range []string{"late", "unused", "redeemed"} {
		redeem := mode == "redeemed"
		a, b, owner, child := reservationCalls(t)
		done := make(chan struct{})
		reap := sync.OnceFunc(func() { close(done) })
		defer reap()
		receipt, err := a.Start(t.Context(), owner, func(context.Context) (PreparedLaunch, error) {
			return func(context.Context) (LaunchResult, error) {
				return LaunchResult{Delivery: contract.Dispatched, Handle: "process", LocalDone: done}, nil
			}, nil
		})
		if err != nil || receipt.Reservation == "" {
			t.Fatalf("leader: %+v %v", receipt, err)
		}
		child.Reservation = receipt.Reservation
		if redeem {
			if _, err := b.acquire(t.Context(), child); err != nil {
				t.Fatal(err)
			}
		}
		reap()
		if mode == "late" {
			if _, err := b.acquire(t.Context(), child); err == nil {
				t.Fatal("late follower redeemed after leader reaped")
			}
		}
		// Acquiring the sole native slot waits for the release goroutine.
		probe := owner
		probe.Intent.SlotGroup = nil
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, err = a.acquire(ctx, probe)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		a.set.mu.Lock()
		pending, used := len(a.set.groups), b.used
		a.set.mu.Unlock()
		if pending != 0 || (redeem && used != 1) || (!redeem && used != 0) {
			t.Fatalf("redeemed=%v pending=%d used=%d", redeem, pending, used)
		}
		if redeem {
			b.release()
		}
		a.release()
	}
}

func TestReservationMissingLeaderLifetime(t *testing.T) {
	a, b, owner, _ := reservationCalls(t)
	receipt, err := a.Start(t.Context(), owner, func(context.Context) (PreparedLaunch, error) {
		return func(context.Context) (LaunchResult, error) {
			return LaunchResult{Delivery: contract.Dispatched, Handle: "original"}, nil
		}, nil
	})
	if err == nil || receipt.Delivery != contract.Dispatched || receipt.Handle != "original" || receipt.Reservation != "" || a.used != 0 || b.used != 0 || len(a.set.groups) != 0 {
		t.Fatalf("missing lifetime: %+v %v", receipt, err)
	}
}
