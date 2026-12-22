package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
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
	mu        sync.Mutex
	slot      atomic.Pointer[RunSlot]
	revision  uint64
	recovered bool
	paused    bool
}

// RunSlot is the process-local ownership token for a new Run. It cannot be
// released by a later Run that happens to reuse the same textual ID.
type RunSlot struct{ runID string }

// RunID is the Run associated with this ownership token.
func (s *RunSlot) RunID() string { return s.runID }

// Refresh scans original Run records while intake is closed. An unresolved
// record keeps intake closed until a later scan confirms the persisted fix.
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
	g.mu.Lock()
	defer g.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if revision != g.revision {
		return nil, ErrRecoveryPending
	}
	g.recovered = len(pending) == 0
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

// Acquire takes the single process-local slot after the caller's admission
// checks. The caller owns the token until durable terminal release or rollback.
func (g *AdmissionGate) Acquire(runID string) (*RunSlot, error) {
	if runID == "" {
		return nil, errors.New("slot requires a run ID")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.paused {
		return nil, ErrIntakePaused
	}
	if !g.recovered {
		return nil, ErrRecoveryPending
	}
	slot := &RunSlot{runID: runID}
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
