package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

var (
	// ErrRecoveryPending means startup or an invalidation has not been reconciled.
	ErrRecoveryPending = errors.New("run recovery is pending")
	// ErrIntakePaused means new admissions are administratively paused.
	ErrIntakePaused = errors.New("run intake is paused")
	// ErrRunSlotBusy means another run still owns the execution slot.
	ErrRunSlotBusy = errors.New("another run owns the execution slot")
)

// RecoveryReader returns a consistent persisted list of runs that still need isolation.
type RecoveryReader interface {
	RecoverySnapshot(context.Context) ([]contract.RecoveryRun, error)
}

// AdmissionGate controls new Run acceptance. The zero value starts closed for
// recovery. The gate does not prevent querying or stopping original operations.
type AdmissionGate struct {
	mu                    sync.Mutex
	slot                  atomic.Pointer[RunSlot]
	revision              uint64
	caseRead, appliedRead uint64
	recovered             bool
	paused                bool
	cases                 []persistence.TaskCase
	writes                int
}

// RunSlot is the process-local ownership token for a new Run. It cannot be
// released by a later Run that happens to reuse the same textual ID.
type RunSlot struct {
	runID       string
	targets     []planner.TargetIdentity
	abort       func()
	interrupted bool
}

// RunID is the Run associated with this ownership token.
func (s *RunSlot) RunID() string { return s.runID }

// Refresh keeps global intake closed for unfinished Runs. A verified
// post-terminal case restricts only the original target.
func (g *AdmissionGate) Refresh(ctx context.Context, reader RecoveryReader) ([]contract.RecoveryRun, error) {
	g.mu.Lock()
	if g.slot.Load() != nil {
		g.mu.Unlock()
		return nil, ErrRunSlotBusy
	}
	g.recovered = false
	g.revision++
	revision := g.revision
	g.mu.Unlock()
	if reader == nil {
		return nil, errors.New("recovery scan requires an original record store")
	}

	pending, err := reader.RecoverySnapshot(ctx)
	var cases []persistence.TaskCase
	if source, ok := reader.(taskCaseSource); ok && err == nil {
		cases, err = source.OpenTaskCases(ctx)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if revision != g.revision || g.writes != 0 {
		return nil, ErrRecoveryPending
	}
	g.revision++ // Discard case reads that overlapped this recovery snapshot.
	g.cases = cases
	g.recovered = true
	for _, run := range pending {
		if !scopedRecovery(run, cases) {
			g.recovered = false
			break
		}
	}
	return pending, nil
}

// Invalidate closes intake after a newly observed inconsistency. It also
// invalidates outstanding scans so an older empty read cannot reopen intake.
func (g *AdmissionGate) Invalidate() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.recovered = false
	g.revision++
}

// SetPaused changes the current process's administrative intake flag.
// Recovery still gates intake after a pause is lifted.
func (g *AdmissionGate) SetPaused(paused bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.paused = paused
}

// checkIntake avoids tool preflight during recovery. It reserves nothing.
// acquire must check again under the slot lock after preflight.
func (g *AdmissionGate) checkIntake() error {
	if g == nil {
		return ErrRecoveryPending
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.intakeErrorLocked()
}

func (g *AdmissionGate) intakeErrorLocked() error {
	if g.paused {
		return ErrIntakePaused
	}
	if !g.recovered {
		return ErrRecoveryPending
	}
	return nil
}

// Acquire takes the single process-local slot after the caller's admission
// checks. The caller owns the token until durable terminal release or rollback.
func (g *AdmissionGate) Acquire(runID string) (*RunSlot, error) {
	return g.acquire(runID, "", nil)
}

func (g *AdmissionGate) acquire(runID, retryOf string, steps []planner.ExecutionStep) (*RunSlot, error) {
	if runID == "" {
		return nil, errors.New("slot requires a run ID")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.intakeErrorLocked(); err != nil {
		return nil, err
	}
	// An explicit retry depends on its source remaining released even
	// if another incident already blocks the same resource.
	if retryOf != "" {
		for _, item := range g.cases {
			if item.Run == retryOf {
				return nil, persistence.ErrRetryBlocked
			}
		}
	}
	slot := &RunSlot{runID: runID}
	for _, step := range steps {
		slot.targets = append(slot.targets, step.Target)
	}
	for _, item := range g.cases {
		if len(steps) == 0 || slot.conflicts(item.Target) {
			return nil, ErrRecoveryPending
		}
	}
	if !g.slot.CompareAndSwap(nil, slot) {
		return nil, ErrRunSlotBusy
	}
	return slot, nil
}

// ReleaseConfirmed returns the slot only for the original token. Runtime
// calls it after a definitive rollback or a confirmed terminal and release record.
func (g *AdmissionGate) ReleaseConfirmed(slot *RunSlot) bool {
	return slot != nil && g.slot.CompareAndSwap(slot, nil)
}
