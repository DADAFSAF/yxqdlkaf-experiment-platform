package runtime

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

type delayedLedger struct {
	testExecutionLedger
	after    func()
	recorded contract.ExecutionCall
	fact     contract.ReceiptFact
}

func (l *delayedLedger) RecordCall(_ context.Context, c contract.ExecutionCall) error {
	l.recorded = c
	l.after()
	return nil
}
func (l *delayedLedger) RecordReceipt(_ context.Context, f contract.ReceiptFact) error {
	l.fact = f
	l.receipts++
	return nil
}

type deadlineRouter struct {
	countingRouter
	controls int
}

func (r *deadlineRouter) Control(context.Context, contract.ControlCall) (contract.ControlReceipt, error) {
	r.controls++
	return contract.ControlReceipt{}, nil
}

func TestNoForwardAfterCallCommit(t *testing.T) {
	for _, mode := range []string{"expiry", "withdrawal", "stop", "inspect"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				until := time.Now().Add(time.Second)
				gate := testStartGate(t, until, nil)
				c := authorizeStart(t, gate, "step", "request", until, time.Time{})
				l := &delayedLedger{after: func() { time.Sleep(time.Second) }}
				r := new(deadlineRouter)
				d := RecordedDispatch{Ledger: l, Router: r}
				code := "deadline_exceeded"
				if mode == "withdrawal" {
					l.after = gate.Close
					code = "canceled"
				}
				var err error
				if mode == "inspect" || mode == "stop" {
					_, err = d.Control(t.Context(), originalControlCall(c.Intent, "original", contract.Action(mode), until))
				} else {
					_, err = d.Start(t.Context(), c)
				}
				if err == nil || r.starts+r.controls != 0 || l.receipts != 1 || l.fact.Call != l.recorded || l.fact.Delivery != contract.NotDispatched || l.fact.ErrorCode != code || l.fact.Snapshot != nil || l.fact.StartHandle != "" {
					t.Fatalf("dispatches=%d writes=%d fact=%+v err=%v", r.starts+r.controls, l.receipts, l.fact, err)
				}
			})
		})
	}
}

func TestStartDeadlineThroughValidation(t *testing.T) {
	for _, expire := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			end := time.Now().Add(time.Minute)
			until := time.Now().Add(time.Second)
			c := authorizeStart(t, testStartGate(t, end, nil), "step", "request", end, until)
			k := dispatch.Binding{Provider: c.Intent.Provider, Executor: c.Intent.Executor, Digest: c.Intent.BindingDigest}
			check := func(ctx context.Context) {
				if got, ok := ctx.Deadline(); !ok || !got.Equal(until) {
					t.Errorf("expected deadline %v got %v", until, got)
				}
			}
			calls := 0
			start := testStarter(func(ctx context.Context, c contract.StartCall) (contract.StartReceipt, error) {
				check(ctx)
				calls++
				return (&countingRouter{}).Start(ctx, c)
			})
			router, err := dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{k: {Start: start}}, func(ctx context.Context, _ contract.OperationIntent, a contract.ExecutionCall) error {
				check(ctx)
				if !a.Deadline.Equal(until) {
					t.Fatal("changed deadline")
				}
				if expire {
					time.Sleep(time.Second)
				}
				return nil
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			out, err := router.Start(t.Context(), c)
			if expire && (calls != 0 || out.Delivery != contract.NotDispatched || !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, ErrLaunchExpired)) || !expire && (calls != 1 || err != nil) {
				t.Fatalf("starts=%d error=%v", calls, err)
			}
		})
	}
}

func TestLaunchTimeline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		end := time.Now().Add(time.Minute)
		gate := testStartGate(t, end, nil)
		pool, err := executor.NewStartPool(1)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		run := func(id string, wait time.Duration, prepare time.Duration) contract.StartReceipt {
			call := authorizeStart(t, gate, id, id, end, time.Now().Add(wait))
			receipt, err := pool.Start(t.Context(), call, func(context.Context) (executor.PreparedLaunch, error) {
				time.Sleep(prepare)
				return func(context.Context) (executor.LaunchResult, error) {
					if id != "owner" {
						t.Errorf("unexpected launch %s", id)
					}
					return executor.LaunchResult{Delivery: contract.Dispatched, Handle: "owner", LocalDone: done}, nil
				}, nil
			})
			if id == "owner" && err != nil || id != "owner" && (!errors.Is(err, context.DeadlineExceeded) || receipt.Delivery != contract.NotDispatched) {
				t.Errorf("call=%s err=%v receipt=%+v", id, err, receipt)
			}
			return receipt
		}
		owner := run("owner", 10*time.Second, time.Second)
		queued := run("queued", time.Second, 0)
		close(done)
		synctest.Wait()
		preparing := run("preparing", time.Second, 2*time.Second)
		if owner.Timing.ClaimedAt.IsZero() || owner.Timing.AcquiredAt.IsZero() || !owner.Timing.ClaimedAt.After(owner.Timing.AcquiredAt) ||
			queued.Timing.WaitingAt.IsZero() || !queued.Timing.AcquiredAt.IsZero() || !queued.Timing.ClaimedAt.IsZero() ||
			preparing.Timing.AcquiredAt.IsZero() || !preparing.Timing.ClaimedAt.IsZero() || !preparing.ObservedAt.After(preparing.Timing.AcquiredAt) {
			t.Fatalf("owner=%+v queued=%+v preparing=%+v", owner, queued, preparing)
		}
	})
}

func TestRecoveryKeepsOriginalCleanupBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		end := time.Now().Add(time.Second)
		a := contract.RecoveryAttempt{CleanupDeadline: &end}
		if shorter := recoveryDeadline(t.Context(), a, 500*time.Millisecond); !shorter.Before(end) {
			t.Fatal("ignored shorter budget")
		}
		time.Sleep(2 * time.Second)
		if got := recoveryDeadline(t.Context(), a, time.Minute); !got.Equal(end) {
			t.Fatalf("extended original deadline %v to %v", end, got)
		}
	})
}

func TestRejectedDispatchObservedAtDecision(t *testing.T) {
	for _, action := range []contract.Action{contract.ActionStart, contract.ActionInspect, contract.ActionStop} {
		t.Run(string(action), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				deadline := time.Now().Add(time.Second)
				c := authorizeStart(t, testStartGate(t, deadline, nil), "step", "request", deadline, time.Time{})
				k := dispatch.Binding{Provider: c.Intent.Provider, Executor: c.Intent.Executor, Digest: c.Intent.BindingDigest}
				target := new(deadlineRouter)
				wait := func(ctx context.Context) error {
					<-ctx.Done()
					return ctx.Err()
				}
				router, err := dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{k: {Start: target, Control: target}},
					func(ctx context.Context, _ contract.OperationIntent, _ contract.ExecutionCall) error {
						return wait(ctx)
					},
					func(ctx context.Context, _ contract.ControlCall) error { return wait(ctx) })
				if err != nil {
					t.Fatal(err)
				}
				ledger := &delayedLedger{after: func() {}}
				d := RecordedDispatch{Ledger: ledger, Router: router}
				if action == contract.ActionStart {
					_, err = d.Start(t.Context(), c)
				} else {
					_, err = d.Control(t.Context(), originalControlCall(c.Intent, "original", action, deadline))
				}
				f := ledger.fact
				if !errors.Is(err, context.DeadlineExceeded) || ledger.receipts != 1 || target.starts+target.controls != 0 ||
					f.Delivery != contract.NotDispatched || f.ErrorCode != "deadline_exceeded" || !f.ObservedAt.Equal(deadline) ||
					f.Timing != (contract.LaunchTiming{}) || f.Snapshot != nil {
					t.Fatalf("calls=%d receipts=%d delivery=%s error=%v observed=%v deadline=%v", target.starts+target.controls, ledger.receipts, f.Delivery, err, f.ObservedAt, deadline)
				}
			})
		})
	}
}
