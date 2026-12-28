package runtime

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// Only the recording process occupies a local slot for its whole lifetime.
// The HTTP follower redeems the second slot for its submit call alone.
type captureOverlap struct {
	acknowledged bool // Only the recording worker reads and writes the stop acknowledgement.
	stopAfter    *scenario.Dependency
	trigger      chan bool
	group        contract.SlotGroup
	mu           sync.Mutex
	owner        contract.StartCall
	token        string
}

func newCaptureOverlap(parent, child planner.ExecutionStep) *captureOverlap {
	return &captureOverlap{stopAfter: parent.StopAfter, trigger: make(chan bool, 1), group: contract.SlotGroup{
		CooperativeStop: parent.StopAfter != nil, Stage: "capture:" + parent.ID, Leader: parent.ID, Members: map[string]contract.Ref{
			parent.ID: parent.Binding.ExecutorImplementation, child.ID: child.Binding.ExecutorImplementation,
		},
	}}
}

func (o *captureOverlap) groupFor(key string) *contract.SlotGroup {
	if o == nil {
		return nil
	}
	if _, ok := o.group.Members[key]; !ok {
		return nil
	}
	return &o.group
}
func (o *captureOverlap) remember(call contract.StartCall, token string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.owner, o.token = call, token
}
func (o *captureOverlap) followerToken(key string) string {
	if o.groupFor(key) == nil || key == o.group.Leader {
		return ""
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.token
}

// watch ends outstanding capacity even if the leader receipt is still
// in transit. Join before releasing the Run and check the returned token.
func (o *captureOverlap) watch(ctx context.Context, d RecordedDispatch, g *StartGate) func() error {
	done := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { done <- o.withdraw(d, g) })
	return func() error {
		var err error
		if !stop() {
			err = <-done
		}
		return errors.Join(err, o.withdraw(d, g))
	}
}

func (o *captureOverlap) withdraw(d RecordedDispatch, g *StartGate) error {
	o.mu.Lock()
	owner, token := o.owner, o.token
	o.mu.Unlock()
	if owner.Permit == nil {
		return nil
	}
	return d.WithdrawReservation(g, owner, token)
}

// waitNative samples only an opted-in recorder. Inspection is serialized
// with final collection so that no late sample can reopen the dependency.
func (r *TrafficRuntime) waitNative(ctx context.Context, session contract.ProcessSession, handle string, intent contract.OperationIntent, state *trafficRunControl) error {
	if state.readiness[intent.StepKey] != contract.CaptureOpenV1 {
		return session.Wait(ctx)
	}
	defer state.gate.observeLive(intent.StepKey, time.Time{})
	ready := false
	for {
		wait, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		err := session.Wait(wait)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return err
		}
		if ready && state.overlap.planned(intent.StepKey) {
			select {
			case met := <-state.overlap.trigger:
				if !met {
					return errors.New("normal stop prerequisite failed")
				}
				return r.finishCapture(ctx, session, handle, intent, state)
			default:
			}
		}
		start := time.Now()
		probe, finish := context.WithTimeout(ctx, 2*time.Second)
		deadline, _ := probe.Deadline()
		call := originalControlCall(intent, handle, contract.ActionInspect, deadline)
		reply, err := r.Dispatch.Control(probe, call)
		finish()
		if !reply.Stored && reply.Fact.ResultID != "" {
			save, release := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			reply, err = r.Dispatch.RetryReceipt(save, reply)
			release()
		}
		if err != nil || !reply.Stored {
			if ready {
				state.gate.observeLive(intent.StepKey, time.Time{})
			}
			if !reply.Stored && persistence.StorageInterrupted(err) {
				state.mu.Lock()
				state.enterStorageOutage(time.Time{})
				state.mu.Unlock()
			}
			return errors.Join(errors.New("capture inspection unconfirmed"), err)
		}
		f := reply.Fact
		s := f.Snapshot
		if f.Delivery != contract.Dispatched || f.ErrorCode != "" || s == nil || !s.OutputPresent || s.Exited || s.Reclaimed || s.CleanupPending || f.ObservedAt.IsZero() || !f.ObservedAt.Before(intent.Deadline) {
			if ready {
				state.gate.observeLive(intent.StepKey, time.Time{})
			}
			continue
		}
		if ready {
			state.gate.observeLive(intent.StepKey, minTime(start.Add(3*time.Second), intent.Deadline))
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := r.publishReady(ctx, intent, reply, state, true, start); err != nil {
			return err
		}
		ready = true
	}
}

func (o *captureOverlap) planned(step string) bool {
	return o != nil && o.stopAfter != nil && o.group.Leader == step
}

// Only the scheduler publishes a terminal decision after the step commit.
func (o *captureOverlap) committed(c persistence.TrafficCompletion) {
	if o != nil && o.stopAfter != nil && c.StepKey == o.stopAfter.Step {
		o.trigger <- o.stopAfter.Gate == scenario.AfterTerminal || (!c.Skipped && c.FailureCode == "")
	}
}

func (r *TrafficRuntime) finishCapture(ctx context.Context, session contract.ProcessSession, handle string, intent contract.OperationIntent, state *trafficRunControl) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if cancelled, err := state.decision(); err != nil {
		return err
	} else if cancelled {
		return errRunCancelled
	}
	stop, cancel := context.WithTimeout(ctx, trafficStopBudget)
	defer cancel()
	deadline, _ := stop.Deadline()
	call := originalControlCall(intent, handle, contract.ActionStop, deadline)
	call.NormalStop = true
	outcome, err := r.Dispatch.Control(stop, call)
	if !outcome.Stored && outcome.Fact.ResultID != "" {
		save, release := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		outcome, err = r.Dispatch.RetryReceipt(save, outcome)
		release()
	}
	if !outcome.Stored && persistence.StorageInterrupted(err) {
		state.mu.Lock()
		state.enterStorageOutage(time.Time{})
		state.mu.Unlock()
	}
	if err != nil || !outcome.Stored || outcome.Fact.ErrorCode != "" || outcome.Fact.Delivery != contract.Dispatched {
		return errors.Join(errors.New("cooperative stop unconfirmed"), err)
	}
	state.overlap.acknowledged = true
	// Missing completion falls back to the original forced-stop path.
	return session.Wait(stop)
}

func sustainCapture(ctx context.Context, d RecordedDispatch, c *trafficRunControl, parent, child planner.ExecutionStep) (sustainedLink, error) {

	if err := c.gate.bindLive(ctx, parent.ID, child.ID); err != nil {
		return sustainedLink{}, err
	}
	c.overlap = newCaptureOverlap(parent, child)
	finish := c.overlap.watch(c.gate.live.ctx, d, c.gate)
	return sustainedLink{committed: c.overlap.committed, finish: func() error { defer c.gate.disposeLive(); return finish() }}, nil
}

func validCaptureLink(steps []planner.ExecutionStep, parent, child planner.ExecutionStep) bool {
	return len(steps) == 2 && parent.Binding.Readiness == contract.CaptureOpenV1 && !child.Binding.InspectOnly
}
