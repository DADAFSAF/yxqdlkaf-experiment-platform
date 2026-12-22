package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// loadDependency only consumes committed observations of the bound operation.
// A gap ends the current eligibility interval, never the original step budget.
type loadDependency struct {
	child                                  string
	stableInterval                         *stableLoadSpan
	advanced                               chan struct{}
	origin                                 contract.LoadOrigin
	done                                   <-chan struct{}
	width, age, stable                     time.Duration
	minStarts, maxDropped, stopErrorBPS    int64
	since, end, until, budgetEnd, deadline time.Time
	covered                                time.Duration
	timer                                  *time.Timer
}

// BindLoad ties a dependent launch to the live channel of the original load operation.
func (g *StartGate) BindLoad(op contract.OperationIntent, child string, done <-chan struct{}) error {
	i, origin, err := capability.DecodeLoadStart(op)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || g.load != nil || g.live != nil || child == "" || child == op.StepKey || op.RunID != g.runID || done == nil ||
		op.RecordedAt.IsZero() || !op.Deadline.After(op.RecordedAt) || g.hasChildLocked(child) {
		return ErrLaunchIdentity
	}
	c := i.Controls
	g.load = &loadDependency{child: child, origin: origin, done: done, since: op.RecordedAt, deadline: op.Deadline,
		width: time.Duration(c.WindowMS) * time.Millisecond, age: time.Duration(c.MaxAgeMS) * time.Millisecond, stable: time.Duration(c.StableMS) * time.Millisecond,
		minStarts: c.MinimumWindowStarts(), maxDropped: c.MaxDroppedPerWindow, stopErrorBPS: c.StopErrorBPS}
	return nil
}

func (g *StartGate) hasChildLocked(key string) bool {
	for _, p := range g.calls {
		if p.identity.StepKey == key {
			return true
		}
	}
	return false
}

func (l *loadDependency) ended() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// invalidateLoadLocked retires every old waiting permit, including a claim
// between the pool and the native launch. A later window needs a new request.
func (g *StartGate) invalidateLoadLocked() {
	l := g.load
	if l.stableInterval != nil {
		close(l.stableInterval.lost)
		l.stableInterval = nil
		close(l.advanced)
		l.advanced = nil
	}
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if l.covered >= l.stable {
		for _, p := range g.calls {
			if p.identity.StepKey == l.child {
				p.close()
			}
		}
	}
	l.covered = 0
	l.until = time.Time{}
}

func (g *StartGate) loadValidLocked(now time.Time) bool {
	l := g.load
	if l.ended() || !now.Before(l.until) {
		g.invalidateLoadLocked()
		return false
	}
	return l.covered >= l.stable
}

func (l *loadDependency) windowError(w contract.LoadObservation, now time.Time) error {
	if w.Start.Before(l.since) || w.End.After(l.deadline) || w.End.Sub(w.Start) != l.width ||
		w.ReceivedAt.Before(w.End) || w.ReceivedAt.After(now) || !capability.ValidLoadCounts(w) {
		return errLoadObservation
	}
	if capability.LoadLimitReached(w, l.stopErrorBPS) {
		return errLoadLimit
	}
	return nil
}

func (l *loadDependency) qualified(w contract.LoadObservation, now time.Time) bool {
	return w.Covered && w.Starts >= l.minStarts && w.Dropped <= l.maxDropped &&
		now.Before(l.deadline) && now.Before(w.End.Add(l.age))
}

// acceptLoad is invoked only after evidence persistence. Receipt time cannot
// extend freshness. A duplicate does not renew the timer or add coverage.
func (g *StartGate) acceptLoad(w contract.LoadObservation) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	l := g.load
	if l == nil || g.closed || g.stepsClosed[l.child] || w.Origin != l.origin {
		return false
	}
	now := g.now()
	if l.ended() {
		g.invalidateLoadLocked()
		return false
	}
	if !w.End.After(l.end) {
		return false
	}
	if l.windowError(w, now) != nil {
		g.invalidateLoadLocked()
		return false
	}
	previous := l.end
	l.end = w.End
	if w.Start.Before(previous) || !l.qualified(w, now) {
		g.invalidateLoadLocked()
		return false
	}
	if !previous.Equal(w.Start) || !now.Before(l.until) {
		g.invalidateLoadLocked()
	}
	l.until = minTime(l.deadline, w.End.Add(l.age))
	l.covered = min(l.covered+l.width, l.stable)
	if l.covered < l.stable {
		return false
	}
	if l.timer != nil {
		l.timer.Stop()
	}
	if l.stableInterval == nil {
		l.stableInterval = &stableLoadSpan{start: w.End.Add(-l.stable), lost: make(chan struct{})}
	} else {
		close(l.advanced)
	}
	l.stableInterval.end = w.End
	l.advanced = make(chan struct{})
	l.timer = time.AfterFunc(l.until.Sub(now), func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if !g.closed {
			g.loadValidLocked(g.now())
		}
	})
	return true
}

// LoadJournal confirms one immutable event in the original Run timeline.
type LoadJournal interface {
	RecordLoadWindow(context.Context, contract.LoadObservation) error
}

// CommitLoad is the single-consumer handoff from the Provider stream. A write
// failure invalidates queued launches. Never grant permission on an unconfirmed
// event. Expiry and process exit are checked again after the write.
func (g *StartGate) CommitLoad(ctx context.Context, journal LoadJournal, w contract.LoadObservation) (bool, error) {
	g.mu.Lock()
	if g.load == nil || g.load.origin != w.Origin || g.closed || journal == nil {
		g.mu.Unlock()
		return false, ErrLaunchIdentity
	}
	// Bad news must revoke a queued or claimed permit before a slow write.
	// Only a committed, still-fresh observation may create new permission.
	l := g.load
	var stop error
	if w.End.After(l.end) {
		now := g.now()
		stop = l.windowError(w, now)
		if stop != nil || !l.qualified(w, now) || !w.Start.Equal(l.end) || l.ended() {
			g.invalidateLoadLocked()
		}
		if stop != nil {
			g.closeStepLocked(l.child)
		}
	}
	g.mu.Unlock()
	err := journal.RecordLoadWindow(ctx, w)
	if stop != nil || err != nil || ctx.Err() != nil {
		g.mu.Lock()
		g.invalidateLoadLocked()
		g.mu.Unlock()
		return false, errors.Join(stop, err, ctx.Err())
	}
	return g.acceptLoad(w), nil
}
