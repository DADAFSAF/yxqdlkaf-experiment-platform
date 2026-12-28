package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type pendingAdmission struct {
	admission persistence.Admission
	slot      *RunSlot
	cancel    context.CancelFunc
	revision  uint64
}

// resolveLater retains a single candidate under r.mu. Its lifetime belongs to
// the service, independently of the submitting connection.
func (r *TrafficRuntime) resolveLater(slot *RunSlot, admission persistence.Admission, xid string, plan planner.Snapshot) {
	ctx, cancel := context.WithCancel(r.Parent)
	p := &pendingAdmission{admission: admission, slot: slot, cancel: cancel}
	r.pending = p
	r.workers.Go(func() {
		defer cancel()
		delay := 100 * time.Millisecond
		for ctx.Err() == nil {
			r.mu.Lock()
			revision := p.revision
			r.mu.Unlock()
			lookup, stop := context.WithTimeout(ctx, 3*time.Second)
			accepted, err := r.Store.ResolveAdmission(lookup, admission, xid)
			stop()
			if r.finishAdmission(p, revision, accepted, err, plan) {
				return
			}
			if err != nil && r.ReportError != nil && !errors.Is(err, persistence.ErrAdmissionCommitUnknown) {
				r.ReportError(err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(delay*2, 5*time.Second)
		}
	})
}

func (r *TrafficRuntime) finishAdmission(p *pendingAdmission, revision uint64, accepted persistence.AcceptedRun, err error, plan planner.Snapshot) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.Parent.Err() != nil || r.pending != p || r.Gate.slot.Load() != p.slot {
		return true
	}
	if revision != p.revision {
		return false
	}
	if errors.Is(err, persistence.ErrAdmissionRolledBack) {
		r.pending = nil
		r.Gate.ReleaseConfirmed(p.slot)
		return true
	}
	if err != nil || accepted.RunID != p.slot.RunID() {
		return false
	}
	r.pending = nil
	_, err = r.startAccepted(p.slot, accepted, plan, p.admission)
	if err != nil && r.ReportError != nil {
		r.ReportError(err)
	}
	return true
}
