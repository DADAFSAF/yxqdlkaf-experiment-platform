package runtime

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

var (
	// ErrLaunchClosed means Runtime withdrew the launch before it was claimed.
	ErrLaunchClosed = errors.New("runtime launch permission closed")
	// ErrLaunchExpired means the operation or its readiness evidence expired.
	ErrLaunchExpired = errors.New("runtime launch deadline or evidence expired")
	// ErrLaunchClaimed means the one-use launch permission was consumed.
	ErrLaunchClaimed = errors.New("runtime launch permission already claimed")
	// ErrLaunchIdentity means the registered launch identity does not match.
	ErrLaunchIdentity = errors.New("runtime launch identity mismatch")
)

// StartGate owns the ordinary launch state for one live Run. Restart recovery
// must reconcile persisted operations instead of recreating permits from old state.
type StartGate struct {
	mu                sync.Mutex
	runID             string
	deadline          time.Time
	now               func() time.Time
	closed            bool
	live              *liveDependency
	load              *loadDependency
	stepsClosed       map[string]bool
	calls             map[string]*startPermit
	claimedOperations map[string]bool
}

// NewStartGate creates the in-memory gate for the accepted Run and original deadline.
func NewStartGate(runID string, deadline time.Time, now func() time.Time) (*StartGate, error) {
	if runID == "" || deadline.IsZero() {
		return nil, ErrLaunchIdentity
	}
	if now == nil {
		now = time.Now
	}
	return &StartGate{
		runID: runID, deadline: deadline, now: now, stepsClosed: make(map[string]bool),
		calls: make(map[string]*startPermit), claimedOperations: make(map[string]bool),
	}, nil
}

// Authorize creates one live request from a confirmed start intent. The runtime
// supplies the validity limit of its already-verified prerequisites.
func (g *StartGate) Authorize(intent ConfirmedIntent, requestID string, evidenceUntil time.Time) (contract.StartCall, error) {
	return g.AuthorizeReserved(intent, requestID, evidenceUntil, "")
}

// AuthorizeReserved binds a follower's live reservation to its one-use permit.
func (g *StartGate) AuthorizeReserved(intent ConfirmedIntent, requestID string, evidenceUntil time.Time, reservation string) (contract.StartCall, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	// Check the original interval under the same lock that revokes permits.
	// A gap followed by new evidence during confirmation cannot revive it.
	select {
	case <-intent.dependencyLost:
		return contract.StartCall{}, ErrLaunchExpired
	default:
	}
	op := intent.operation
	if op.ModelReservation != nil {
		snapshot := *op.ModelReservation
		op.ModelReservation = &snapshot
	}
	if op.SlotGroup != nil {
		group := *op.SlotGroup
		group.Members = maps.Clone(group.Members)
		op.SlotGroup = &group
		if (group.Leader == op.StepKey) != (reservation == "") {
			return contract.StartCall{}, ErrLaunchIdentity
		}
	} else if reservation != "" {
		return contract.StartCall{}, ErrLaunchIdentity
	}
	op.Binding = append(op.Binding[:0:0], op.Binding...)
	op.Payload = append(op.Payload[:0:0], op.Payload...)
	if op.RunID != g.runID || requestID == "" || op.StepKey == "" ||
		op.AttemptID == "" || op.OperationID == "" || op.Action != contract.ActionStart {
		return contract.StartCall{}, ErrLaunchIdentity
	}
	if _, exists := g.calls[requestID]; exists {
		return contract.StartCall{}, ErrLaunchIdentity
	}
	deadline := op.Deadline
	if l := g.load; l != nil && l.child == op.StepKey {
		if !l.budgetEnd.IsZero() && !l.budgetEnd.Equal(deadline) {
			return contract.StartCall{}, ErrLaunchIdentity
		}
	}
	if g.deadline.Before(deadline) {
		deadline = g.deadline
	}
	if !evidenceUntil.IsZero() && evidenceUntil.Before(deadline) {
		deadline = evidenceUntil
	}
	call := contract.StartCall{Reservation: reservation, RequestID: requestID, Intent: op}
	permit := &startPermit{gate: g, identity: call.Identity(), deadline: deadline, done: make(chan struct{})}
	call.Permit = permit
	if err := permit.check(g.now()); err != nil {
		return contract.StartCall{}, err
	}
	if l := g.load; l != nil && l.child == op.StepKey {
		l.budgetEnd = op.Deadline
	}
	g.calls[requestID] = permit
	return call, nil
}

// Withdraw invalidates the original request, for example after evidence changes.
func (g *StartGate) Withdraw(requestID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if call := g.calls[requestID]; call != nil {
		call.close()
	}
}

// CloseStep ends ordinary launch for a single step and wakes its waiting calls.
func (g *StartGate) CloseStep(step string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closeStepLocked(step)
}

func (g *StartGate) closeStepLocked(step string) {
	g.stepsClosed[step] = true
	for _, call := range g.calls {
		if call.identity.StepKey == step {
			call.close()
		}
	}
}

// Close ends ordinary launch for the whole Run and wakes waiting calls.
func (g *StartGate) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
	if g.load != nil {
		g.invalidateLoadLocked()
	}
	for _, call := range g.calls {
		call.close()
	}
}

type startPermit struct {
	gate     *StartGate
	identity contract.StartIdentity
	deadline time.Time
	done     chan struct{}
	closed   bool
	claimed  bool
	entered  bool
}

func (p *startPermit) Deadline() time.Time { return p.deadline }

func (p *startPermit) Done() <-chan struct{} { return p.done }

func (p *startPermit) Check(ctx context.Context, identity contract.StartIdentity) error {
	p.gate.mu.Lock()
	defer p.gate.mu.Unlock()
	if identity != p.identity {
		return ErrLaunchIdentity
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.check(p.gate.now())
}

func (p *startPermit) Claim(ctx context.Context, identity contract.StartIdentity) error {
	p.gate.mu.Lock()
	defer p.gate.mu.Unlock()
	if identity != p.identity {
		return ErrLaunchIdentity
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.check(p.gate.now()); err != nil {
		return err
	}
	p.gate.claimedOperations[p.identity.OperationID] = true
	p.claimed = true
	return nil
}

// LaunchAtBoundary checks the original claim and enters the native launch
// while holding the same lock used to withdraw ordinary starts.
func (p *startPermit) LaunchAtBoundary(ctx context.Context, identity contract.StartIdentity, launch func() error) error {
	p.gate.mu.Lock()
	defer p.gate.mu.Unlock()
	if identity != p.identity || launch == nil || !p.claimed {
		return ErrLaunchIdentity
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.entered {
		return ErrLaunchClaimed
	}
	if p.closed || p.gate.closed || p.gate.stepsClosed[p.identity.StepKey] {
		return ErrLaunchClosed
	}
	now := p.gate.now()
	if !p.gate.liveValidLocked(p.identity.StepKey, now) || !now.Before(p.deadline) {
		return ErrLaunchExpired
	}
	p.entered = true
	return launch()
}

func (p *startPermit) check(now time.Time) error {
	switch {
	case p.closed || p.gate.closed || p.gate.stepsClosed[p.identity.StepKey]:
		return ErrLaunchClosed
	case !p.gate.liveValidLocked(p.identity.StepKey, now) || !now.Before(p.deadline):
		return ErrLaunchExpired
	case p.gate.claimedOperations[p.identity.OperationID]:
		return ErrLaunchClaimed
	default:
		return nil
	}
}

func (p *startPermit) close() {
	if !p.closed {
		p.closed = true
		close(p.done)
	}
}

func (p *startPermit) ClosedFor(id contract.StartIdentity) bool {
	p.gate.mu.Lock()
	defer p.gate.mu.Unlock()
	return p.closed && p.identity == id
}
