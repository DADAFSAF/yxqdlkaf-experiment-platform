package runtime

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// A stale or overlapping window must never be promoted by a new interval,
// even if the same operation later reaches the stability threshold again.
func TestLoadRecoveryCoverage(t *testing.T) {
	now := time.Now().UTC()
	g := testStartGate(t, now.Add(time.Minute), func() time.Time { return now })
	defer g.Close()
	done := make(chan struct{})
	width := time.Second
	g.load = &loadDependency{child: "delay", done: done, width: width, age: 3 * width, stable: width, deadline: now.Add(time.Minute), minStarts: 1, stopErrorBPS: 1000}
	push := func(starts int64) bool {
		w := contract.LoadObservation{Start: now, End: now.Add(width), ReceivedAt: now.Add(width), Covered: true, Starts: starts}
		now = w.End
		return g.acceptLoad(w)
	}
	if !push(1) {
		t.Fatal("missing initial window")
	}
	live, ok := g.currentInterval("delay")
	if !ok {
		t.Fatal("no stable interval")
	}
	removed := now.Add(width / 2)
	// Ignore both the window that straddles the commit and an interval
	// that ends before two complete post-commit windows exist.
	if !push(1) || !push(1) {
		t.Fatal("continuity lost")
	}
	if !now.Add(-2 * width).Before(removed) {
		t.Fatal("fixture no longer overlaps commit")
	}
	if !push(1) {
		t.Fatal("no third window")
	}
	if end, ok := g.recoveryCoverage(t.Context(), live, removed, 2*width); !ok || !end.Equal(now) {
		t.Fatalf("wrong recovery boundary %v", end)
	}
	originalEnd := now
	if push(0) || !push(1) {
		t.Fatal("expected loss and renewed qualification")
	}
	if !live.end.Equal(originalEnd) || !live.start.Equal(originalEnd.Add(-4*width)) {
		t.Fatal("evidence crossed a gap into the next stable interval")
	}
	if _, ok := g.recoveryCoverage(t.Context(), live, removed, width); ok {
		t.Fatal("resurrected original interval")
	}
	fresh, ok := g.currentInterval("delay")
	if !ok {
		t.Fatal("missing replacement interval")
	}
	close(done)
	if _, ok := g.recoveryCoverage(t.Context(), fresh, removed, width); ok {
		t.Fatal("exit allowed late recovery")
	}
}

func TestLoadRecoveryWaitsForCompleteWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		g := testStartGate(t, now.Add(time.Minute), time.Now)
		defer g.Close()
		g.load = &loadDependency{child: "delay", done: make(chan struct{}), width: time.Second, age: 3 * time.Second,
			stable: time.Second, deadline: now.Add(time.Minute), minStarts: 1}
		push := func() {
			end := time.Now()
			if !g.acceptLoad(contract.LoadObservation{Start: end.Add(-time.Second), End: end, ReceivedAt: end, Covered: true, Starts: 1}) {
				t.Fatal("missing window")
			}
		}
		push()
		live, ok := g.currentInterval("delay")
		if !ok {
			t.Fatal("no stable interval")
		}
		result := make(chan time.Time, 1)
		go func() {
			end, _ := g.recoveryCoverage(t.Context(), live, now.Add(-time.Millisecond), time.Second)
			result <- end
		}()
		synctest.Wait()
		select {
		case <-result:
			t.Fatal("overlap with cleanup was counted")
		default:
		}
		time.Sleep(time.Second) // advance only the virtual clock
		push()
		if end := <-result; !end.Equal(time.Now()) {
			t.Fatal("missed first complete window")
		}
	})
}

type interventionLedger struct {
	ExecutionLedger
	ExecutionRouter
	duringConfirmation func()
	calls              int
}

func (l *interventionLedger) StoreIntent(context.Context, contract.OperationIntent, []artifact.ProtectedInput) error {
	return nil
}

func (l *interventionLedger) ConfirmIntent(context.Context, contract.OperationIntent, []artifact.ProtectedInput) error {
	l.duringConfirmation()
	return nil
}

func (l *interventionLedger) RecordCall(context.Context, contract.ExecutionCall) error {
	l.calls++
	return errors.New("stop at audit boundary")
}

func TestInterventionKeepsOriginalIntervalDuringConfirmation(t *testing.T) {
	store, err := artifact.OpenLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	index := &handoffIndex{}
	pub, err := artifact.NewPublisher(store, index)
	if err != nil {
		t.Fatal(err)
	}
	lifecycle, err := artifact.NewLifecycle(pub, index)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"renew", "gap_and_recover"} {
		t.Run(name, func(t *testing.T) {
			deadline := time.Now().UTC().Add(time.Minute)
			now := time.Now().UTC().Add(-3 * time.Second)
			g := testStartGate(t, deadline, func() time.Time { return now })
			defer g.Close()
			g.load = &loadDependency{child: "delay", done: make(chan struct{}), width: time.Second, age: 30 * time.Second, stable: time.Second, deadline: deadline, minStarts: 1, stopErrorBPS: 1000}
			push := func(n int64) bool {
				start := now
				now = now.Add(time.Second)
				return g.acceptLoad(contract.LoadObservation{Start: start, End: now, ReceivedAt: now, Covered: true, Starts: n})
			}
			if !push(1) {
				t.Fatal("missing initial interval")
			}
			// Deterministically change the evidence while the original intent is in storage.
			ledger := &interventionLedger{duringConfirmation: func() {
				if name == "gap_and_recover" && push(0) {
					t.Fatal("gap did not revoke readiness")
				}
				if !push(1) {
					t.Fatal("live gate should be ready again")
				}
			}}
			op := contract.OperationIntent{RunID: "run", StepKey: "delay", AttemptID: "a", OperationID: "fault", Action: contract.ActionStart, Deadline: deadline, Payload: []byte(`{"duration_seconds":1,"recovery_ms":1000}`)}
			handoff, err := PrepareIntent(t.Context(), lifecycle, ledger, op, nil)
			if err != nil {
				t.Fatal(err)
			}
			r := TrafficRuntime{Dispatch: RecordedDispatch{Ledger: ledger, Router: ledger}}
			var result persistence.TrafficCompletion
			step := planner.ExecutionStep{ID: op.StepKey, Limits: map[string]int64{"control_budget_ms": 10000}}
			err = r.executeLatency(t.Context(), op, handoff, &trafficRunControl{gate: g}, step, &result)
			if name == "renew" {
				if ledger.calls != 1 {
					t.Fatalf("continuous renewal blocked launch: %v", err)
				}
				return
			}
			if err != nil || result.FailureCode != "dependency_lost" || ledger.calls != 0 || result.AttemptID != op.AttemptID {
				t.Fatalf("old intervention after gap: calls=%d failure=%q attempt=%q err=%v", ledger.calls, result.FailureCode, result.AttemptID, err)
			}
		})
	}
}

func TestLoadRecoveryRejectsInterruptedWait(t *testing.T) {
	// The last sample is visible when the waiter gets the lock back, but
	// the step's budget or cancellation has already ended the intervention.
	now := time.Now().UTC()
	g := testStartGate(t, now.Add(time.Minute), func() time.Time { return now })
	defer g.Close()
	g.load = &loadDependency{child: "delay", done: make(chan struct{}), width: time.Second, age: time.Minute, stable: time.Second, deadline: now.Add(time.Minute), minStarts: 1}
	push := func() {
		now = now.Add(time.Second)
		if !g.acceptLoad(contract.LoadObservation{Start: now.Add(-time.Second), End: now, ReceivedAt: now, Covered: true, Starts: 1}) {
			t.Fatal("missing continuous load")
		}
	}
	push()
	live, ok := g.currentInterval("delay")
	if !ok {
		t.Fatal("missing original interval")
	}
	removed := now
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	push()
	for _, ctx := range []context.Context{cancelled, expired} {
		if end, ok := g.recoveryCoverage(ctx, live, removed, time.Second); ok || !end.IsZero() {
			t.Errorf("reported recovery after %v: %v", ctx.Err(), end)
		}
	}
}

type unfinishedIntervention struct{ trafficRecoveryFixture }

func (*unfinishedIntervention) UnfinishedTrafficSteps(context.Context, string) (map[string]bool, error) {
	return map[string]bool{"delay": true}, nil
}

func TestInterventionRestartAtDispatchBoundary(t *testing.T) {
	binding := planner.ExecutionBinding{
		ProviderImplementation: contract.Ref{ID: capability.ToxiproxyImplementation, Version: "v1"},
		ExecutorImplementation: contract.Ref{ID: capability.ProxyExecutor, Version: "v1"},
		ContractDigest:         "original",
	}
	plan := frozenPolicyPlan{
		{ID: "load", Capability: capability.HTTPLoadRef, AdapterContract: originalSteps.adapters[capability.HTTPLoadRef]},
		{ID: "delay", Capability: capability.NetworkLatencyRef, AdapterContract: originalSteps.adapters[capability.NetworkLatencyRef], Binding: binding,
			Dependencies: []scenario.Dependency{{Step: "load", Gate: scenario.WhileRunning}},
			Intent:       []byte(`{"latency_ms":10}`), Limits: map[string]int64{"control_budget_ms": 10000}},
	}
	for _, name := range []string{"intent_only", "call_recorded_cleanup_expired", "removed_before_restart", "removed_after_budget", "missing_removal_time"} {
		t.Run(name, func(t *testing.T) {
			store := &unfinishedIntervention{}
			ledger := &interventionLedger{}
			review := false
			r := TrafficRecovery{Store: store, Plans: plan, Dispatch: RecordedDispatch{Ledger: ledger, Router: ledger},
				MarkReview: func(context.Context, string) error { review = true; return nil }}
			a := contract.RecoveryAttempt{OperationType: "start", RunID: "run", StepKey: "delay", AttemptID: "a", OperationID: "fault",
				Provider: binding.ProviderImplementation, Executor: binding.ExecutorImplementation, BindingDigest: binding.ContractDigest}
			if name != "intent_only" {
				expired := time.Now().Add(-time.Second)
				a.StartRecorded, a.CleanupDeadline = true, &expired
			}
			removed := time.Now().UTC().Add(-2 * time.Second)
			switch name {
			case "removed_before_restart", "removed_after_budget":
				a.Reclaimed, a.ReleaseObservedAt = true, &removed
				if name == "removed_before_restart" {
					a.CleanupDeadline = nil
				}
			case "missing_removal_time":
				a.Reclaimed = true
			}
			err := r.Sweep(t.Context(), []contract.RecoveryRun{{RunID: "run", PlanID: "plan", Status: "running", TerminalIncomplete: true, Attempts: []contract.RecoveryAttempt{a}}})
			if ledger.calls != 0 {
				t.Fatal("restart dispatched a new operation")
			}
			if a.ReleaseObservedAt != nil {
				if err != nil || review || !store.finished || len(store.steps) != 1 {
					t.Fatalf("committed cleanup lost: review=%v finished=%v err=%v", review, store.finished, err)
				}
				step := store.steps[0]
				if step.FailureCode != "recovery_load_unverified" || step.Latency == nil ||
					!step.Latency.RemovedAt.Equal(removed) || !step.Latency.WindowStart.IsZero() || !step.Latency.WindowEnd.IsZero() {
					t.Fatalf("restart must preserve only the original removal: %+v", step)
				}
			} else if a.StartRecorded {
				if !errors.Is(err, ErrProxyRemovalPending) || !review || store.finished || len(store.steps) != 0 {
					t.Fatalf("unknown delivery lost isolation: review=%v finished=%v err=%v", review, store.finished, err)
				}
			} else if err != nil || review || !store.finished || len(store.steps) != 1 || store.steps[0].AttemptID != a.AttemptID || store.steps[0].FailureCode != "recovery_not_dispatched" {
				t.Fatalf("intent-only recovery: steps=%+v review=%v err=%v", store.steps, review, err)
			}
		})
	}
}
