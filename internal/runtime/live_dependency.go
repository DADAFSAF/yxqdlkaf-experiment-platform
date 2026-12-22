package runtime

import (
	"context"
	"errors"
	"time"
)

var errDependencyLost = errors.New("sustained predecessor no longer confirmed running")

// A Run currently admits one sustained pair. Keep renewal and revocation under
// the same lock as Claim, including when the expiry callback runs late.
type liveDependency struct {
	source, child string
	ctx           context.Context
	cancel        context.CancelCauseFunc
	until         time.Time
	timer         *time.Timer
}

func (g *StartGate) bindLive(ctx context.Context, source, child string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.live != nil || g.load != nil || source == child || source == "" || child == "" {
		return ErrLaunchIdentity
	}
	childCtx, cancel := context.WithCancelCause(ctx)
	g.live = &liveDependency{source: source, child: child, ctx: childCtx, cancel: cancel}
	return nil
}

func (g *StartGate) disposeLive() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.live.timer != nil {
		g.live.timer.Stop()
	}
	g.live.cancel(nil)
}

func (g *StartGate) workerContext(ctx context.Context, key string) context.Context {
	g.mu.Lock()
	defer g.mu.Unlock()
	if l := g.live; l != nil && key == l.child {
		g.liveValidLocked(key, g.now())
		return l.ctx
	}
	return ctx
}

func (g *StartGate) liveValidLocked(key string, now time.Time) bool {
	if g.load != nil && g.load.child == key {
		return g.loadValidLocked(now)
	}
	l := g.live
	if l == nil || key != l.child {
		return true
	}
	if l.until.IsZero() {
		return false
	}
	if !now.Before(l.until) {
		g.loseLiveLocked()
	}
	return l.ctx.Err() == nil
}

func (g *StartGate) loseLiveLocked() {
	l := g.live
	if l.timer != nil {
		l.timer.Stop()
	}
	g.closeStepLocked(l.child)
	l.cancel(errDependencyLost)
}

// Zero means a gap or exit. Before first readiness a queued task may still
// become ready. After readiness a gap permanently retires this request.
func (g *StartGate) observeLive(source string, until time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	l := g.live
	if l == nil || source != l.source || l.ctx.Err() != nil {
		return
	}
	if until.IsZero() && l.until.IsZero() {
		return
	}
	now := g.now()
	if !now.Before(until) || (!l.until.IsZero() && !now.Before(l.until)) {
		g.loseLiveLocked()
		return
	}
	if !until.After(l.until) {
		return
	}
	l.until = until
	if l.timer != nil {
		l.timer.Stop()
	}
	l.timer = time.AfterFunc(until.Sub(now), func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if l.ctx.Err() == nil {
			g.liveValidLocked(l.child, g.now())
		}
	})
}
