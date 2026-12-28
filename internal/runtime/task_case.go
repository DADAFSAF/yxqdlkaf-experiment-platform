package runtime

import (
	"context"
	"slices"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type taskCaseSource interface {
	OpenTaskCases(context.Context) ([]persistence.TaskCase, error)
	RecoveryAttempts(context.Context, string) ([]contract.RecoveryAttempt, error)
}

func scopedRecovery(run contract.RecoveryRun, cases []persistence.TaskCase) bool {
	if !run.OpenRecoveryCase || run.TerminalIncomplete || run.UnreleasedInputs || run.UnreleasedResources {
		return false
	}
	for _, item := range cases {
		if item.Run == run.RunID {
			return true
		}
	}
	return false
}

func (s *RunSlot) conflicts(t planner.TargetIdentity) bool {
	for _, other := range s.targets {
		// A revision change does not establish that the resource was replaced.
		if other.Authority == t.Authority && other.ResourceID == t.ResourceID {
			return true
		}
	}
	return false
}

func (g *AdmissionGate) attach(s *RunSlot, abort func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s.abort = abort
	if s.interrupted {
		abort()
	}
}

// HoldTarget is invoked under the old Run's write lock, before committing a
// new incident. Closing StartGate serializes with Claim and Enter. Never
// acquire the Runtime lock here or release the current owner's slot.
func (g *AdmissionGate) HoldTarget(item persistence.TaskCase) func() {
	g.mu.Lock()
	g.writes++
	g.revision++
	found := false
	for i := range g.cases {
		if g.cases[i].ID == item.ID {
			g.cases[i] = item
			found = true
			break
		}
	}
	if !found {
		g.cases = append(g.cases, item)
	}
	g.interruptConflict(item)
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		g.writes--
		g.revision++
		g.mu.Unlock()
	}
}

func (g *AdmissionGate) interruptConflict(item persistence.TaskCase) {
	if s := g.slot.Load(); item.Confirmed && s != nil && s.runID != item.Run && !s.interrupted && s.conflicts(item.Target) {
		s.interrupted = true
		if s.abort != nil {
			s.abort()
		}
	}
}

// Re-read committed scopes after restart or a lost close acknowledgement.
// A snapshot racing an unresolved write cannot remove a newer hold.
func (g *AdmissionGate) syncCases(ctx context.Context, source taskCaseSource) ([]persistence.TaskCase, error) {
	g.mu.Lock()
	revision := g.revision
	g.caseRead++
	read := g.caseRead
	g.mu.Unlock()
	items, err := source.OpenTaskCases(ctx)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	// A database adapter may finish its read as the caller's timeout or
	// cancellation wins. Only a live read can update the admission holds.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if g.writes != 0 || revision != g.revision {
		return nil, ErrRecoveryPending
	}
	// Admissions and the review worker can read concurrently. Never
	// restore an older isolation after a later read confirmed closure.
	if read < g.appliedRead {
		return slices.Clone(g.cases), nil
	}
	g.appliedRead = read
	// HoldTarget updates the gate in place while the worker uses items.
	g.cases = slices.Clone(items)
	for _, item := range items {
		g.interruptConflict(item)
	}
	return items, nil
}

// The existing single review worker also handles post-terminal checks.
// Each pass reads only open cases. No new Run or ordinary start is issued.
func (r *TrafficRuntime) checkOpenTasks(w *ReviewWorker) error {
	source, ok := w.Store.(taskCaseSource)
	if !ok {
		return nil
	}
	read, cancel := context.WithTimeout(r.Parent, 2*time.Second)
	items, err := r.Gate.syncCases(read, source)
	cancel()
	if err != nil {
		return err
	}
	for _, item := range items {
		if !time.Now().Before(item.Deadline) {
			continue
		}
		ctx, finish := context.WithDeadline(r.Parent, item.Deadline)
		err := w.Recovery.checkTaskCase(ctx, source, item, item.Deadline, false)
		finish()
		if err != nil && r.ReportError != nil && r.Parent.Err() == nil {
			r.ReportError(err)
		}
	}
	return nil
}

func (r TrafficRecovery) checkTaskCase(ctx context.Context, source taskCaseSource, item persistence.TaskCase, deadline time.Time, manual bool) error {
	plan, err := r.Plans.Find(ctx, item.Plan)
	if err != nil {
		return err
	}
	attempts, err := source.RecoveryAttempts(ctx, item.Run)
	if err != nil {
		return err
	}
	if err := validateRecoveryBindings(contract.RecoveryRun{RunID: item.Run, Attempts: attempts}, plan.Execution.Steps); err != nil {
		return err
	}
	for _, a := range attempts {
		if a.OperationID != item.Operation || !recordedStart(a) || !a.Reclaimed || a.Executor.ID != "task-http" {
			continue
		}
		for _, step := range plan.Execution.Steps {
			if step.ID == a.StepKey && step.Target == item.Target {
				return r.confirmOriginalTask(ctx, a, item.ID, deadline, manual || item.StopRecorded || item.ExitObserved)
			}
		}
	}
	return persistence.ErrReceiptConflict
}

func (r TrafficRecovery) confirmOriginalTask(ctx context.Context, a contract.RecoveryAttempt, id string, deadline time.Time, readOnly bool) error {
	op := contract.OperationIntent{RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID, OperationID: a.OperationID, Provider: a.Provider, Executor: a.Executor, Binding: a.Binding, BindingDigest: a.BindingDigest}
	handle := taskHandle(op, a.Handle)
	if handle == "" || handle == "lookup:"+op.OperationID {
		return errTaskUnconfirmed
	}
	send := func(action contract.Action) (*contract.OperationSnapshot, error) {
		c := originalControlCall(op, handle, action, controlDeadline(ctx, 2*time.Second))
		c.RecoveryID, c.CleanupDeadline = id, deadline
		out, err := r.Dispatch.taskControl(ctx, c)
		if err != nil {
			return nil, err
		}
		if !out.Stored || out.Fact.Delivery != contract.Dispatched {
			return nil, errTaskUnconfirmed
		}
		return out.Fact.Snapshot, nil
	}
	state, err := send(contract.ActionInspect)
	if err != nil {
		return err
	}
	if state == nil {
		return errTaskUnconfirmed
	}
	if state.Exited {
		if state.Reclaimed && !state.CleanupPending {
			return nil
		}
		return errTaskCleanupPending
	}
	if readOnly || !taskCanStop(op) || state.RemoteStatus != "running" {
		return errTaskUnconfirmed
	}
	// Stop registration is unique per case, even across process restarts.
	if _, err := send(contract.ActionStop); err != nil {
		return err
	}
	state, err = send(contract.ActionInspect)
	if err != nil {
		return err
	}
	if state == nil || !state.Exited || !state.Reclaimed || state.CleanupPending {
		return errTaskCleanupPending
	}
	return nil
}
