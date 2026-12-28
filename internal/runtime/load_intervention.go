package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type loadReadinessStore interface {
	LoadJournal
	RecordLoadReady(context.Context, contract.LoadObservation) error
}

// The load worker is the only producer of this one-shot scheduler event.
// Later observations renew or revoke the live gate, never the scheduling budget.
type pairedLoadJournal struct {
	store     loadReadinessStore
	windows   LoadJournal // includes the independent reader when configured
	state     *trafficRunControl
	published bool
}

func (j *pairedLoadJournal) RecordLoadWindow(ctx context.Context, w contract.LoadObservation) error {
	ready, err := j.state.gate.CommitLoad(ctx, j.windows, w)
	if err != nil || !ready || j.published {
		return err
	}
	if err := j.store.RecordLoadReady(ctx, w); err != nil {
		return err
	}
	j.published = true
	select {
	case j.state.readyEvents <- stepResult{readyStep: w.Origin.StepKey}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *StartGate) endLoad() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.invalidateLoadLocked()
	g.closeStepLocked(g.load.child)
}

// A closed span remains available to the intervention that owned it.
// Only the gate lock may advance its end, after a qualified durable window.
type stableLoadSpan struct {
	start, end time.Time
	lost       chan struct{}
}

// A fresh interval never reopens an old intervention after a gap.
type loadInterval struct {
	*stableLoadSpan
	done <-chan struct{}
}

func (g *StartGate) currentInterval(child string) (loadInterval, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || g.stepsClosed[child] || g.load == nil || g.load.child != child || !g.loadValidLocked(g.now()) {
		return loadInterval{}, false
	}
	return loadInterval{g.load.stableInterval, g.load.done}, true
}

func (l loadInterval) hold(ctx context.Context, until time.Time) bool {
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-l.lost:
		return false
	case <-l.done:
		return false
	case <-timer.C:
		return true
	}
}

// Count only complete windows starting after the removal transaction returned.
// Every renewal is on the original contiguous interval. Reading the latest end
// also covers multiple renewals between wakeups without buffering samples.
func (g *StartGate) recoveryCoverage(ctx context.Context, l loadInterval, removed time.Time, duration time.Duration) (time.Time, bool) {
	for {
		g.mu.Lock()
		source := g.load
		valid := !g.closed && source != nil && source.stableInterval == l.stableLoadSpan && g.loadValidLocked(g.now())
		if !valid {
			g.mu.Unlock()
			return time.Time{}, false
		}
		end, next := source.end, source.advanced
		g.mu.Unlock()
		if ctx.Err() != nil {
			return time.Time{}, false
		}
		if !end.Add(-duration).Before(removed) {
			return end, true
		}
		select {
		case <-ctx.Done():
			return time.Time{}, false
		case <-l.lost:
			return time.Time{}, false
		case <-l.done:
			return time.Time{}, false
		case <-next:
		}
	}
}

// executeLatency owns one timed intervention. Its independent stop budget is
// available even after cancellation or timeout of the ordinary step.
func (r *TrafficRuntime) executeLatency(ctx context.Context, op contract.OperationIntent, handoff *IntentHandoff, state *trafficRunControl, step planner.ExecutionStep, result *persistence.TrafficCompletion) error {
	var intent capability.LatencyIntent
	budget := time.Duration(step.Limits["control_budget_ms"]) * time.Millisecond
	if budget <= 0 || json.Unmarshal(op.Payload, &intent) != nil || intent.DurationSeconds <= 0 || intent.RecoveryMS <= 0 {
		return errors.Join(ErrUnsupportedPlan, handoff.Discard())
	}
	interval, ok := state.gate.currentInterval(op.StepKey)
	if !ok || ctx.Err() != nil {
		result.FailureCode = "dependency_lost"
		result.Skipped = true
		return handoff.Discard()
	}
	// Reserve at least half of the control budget for original-rule cleanup.
	cutoff := minTime(time.Now().Add(budget/2), op.Deadline.Add(-time.Duration(intent.DurationSeconds)*time.Second-budget/2))
	if !time.Now().Before(cutoff) {
		result.FailureCode = "deadline_exceeded"
		result.Skipped = true
		return handoff.Discard()
	}
	startCtx, cancel := context.WithDeadline(ctx, cutoff)
	started, persisted, startErr := r.start(startCtx, op, handoff, state, interval.lost)
	cancel()
	if persisted {
		result.AttemptID = op.AttemptID
	}
	if started.Stored && started.Fact.Delivery == contract.NotDispatched {
		result.FailureCode = notDispatchedCode(started.Fact.ErrorCode, "step_not_dispatched")
		return nil
	}
	if !persisted || started.Fact.ResultID == "" {
		if errors.Is(startErr, ErrLaunchClosed) || errors.Is(startErr, ErrLaunchExpired) {
			result.FailureCode = "dependency_lost"
			return nil
		}
		return errors.Join(ErrProxyRemovalPending, startErr)
	}
	completed := startErr == nil && interval.hold(ctx, started.Fact.ObservedAt.Add(time.Duration(intent.DurationSeconds)*time.Second))
	// A known, committed handle can still use the bounded outage stop.
	// Inspections and release evidence always require the ordinary ledger.
	stopOriginal := func(cleanup context.Context, call contract.ControlCall) (DispatchOutcome, error) {
		return r.finishTrafficProcess(cleanup, state, call, op, started)
	}
	removed, err := r.Dispatch.removeLatency(context.WithoutCancel(ctx), op, time.Now().Add(budget/2), stopOriginal)
	if err != nil {
		return errors.Join(ErrProxyRemovalPending, startErr, err)
	}
	result.Latency = &persistence.LatencyEvidence{RemovedAt: removed}
	defer func() {
		state.gate.mu.Lock()
		result.Latency.StableStart, result.Latency.StableEnd = interval.start, interval.end
		state.gate.mu.Unlock()
	}()
	if startErr != nil {
		result.FailureCode = "latency_start_unconfirmed"
		return nil
	}
	if errors.Is(context.Cause(ctx), errTrafficStorageOutage) {
		result.FailureCode = "storage_outage"
		return nil
	}
	if !completed {
		result.FailureCode = "dependency_lost"
		return nil
	}
	duration := time.Duration(intent.RecoveryMS) * time.Millisecond
	end, covered := state.gate.recoveryCoverage(ctx, interval, removed, duration)
	if !covered {
		result.FailureCode = "recovery_load_unverified"
		return nil
	}
	result.Latency.WindowStart = end.Add(-duration)
	result.Latency.WindowEnd = end
	return nil
}
