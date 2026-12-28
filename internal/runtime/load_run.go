package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

var (
	errLoadObservation = errors.New("missing or invalid load observation")
	errLoadLimit       = errors.New("measured endpoint error rate reached stop threshold")
)

// waitLoad consumes a standalone load. There is no intervention permit to
// unlock. Only closed, durable windows count, never a terminal aggregate.
func (r *TrafficRuntime) waitLoad(ctx context.Context, session contract.ProcessSession, op contract.OperationIntent, stream contract.LoadStream, state *trafficRunControl) error {
	journal, ok := r.Store.(LoadJournal)
	if !ok || stream == nil {
		return errLoadObservation
	}
	if state.latencyStep != "" {
		store, ok := r.Store.(loadReadinessStore)
		if !ok {
			return errLoadObservation
		}
		if err := state.gate.BindLoad(op, state.latencyStep, stream.Done()); err != nil {
			return err
		}
		defer state.gate.endLoad()
		intent, _, err := capability.DecodeLoadStart(op)
		if err != nil {
			return errLoadObservation
		}
		windows := journal
		if intent.Reader != (contract.ObservationBinding{}) {
			windows = observedReadinessStore{store, r.Dispatch, intent.Reader, intent.Controls}
		}
		journal = &pairedLoadJournal{store: store, windows: windows, state: state}
	}
	history, _ := r.Store.(lateLoadJournal)
	if err := observeLoad(ctx, journal, history, op, stream, r.Dispatch); err != nil {
		return err
	}
	return session.Wait(ctx)
}

// A sealed older window bypasses the live gate and independent collector.
type lateLoadJournal interface {
	RecordLateLoadWindow(context.Context, contract.LoadObservation) error
}

func observeLoad(ctx context.Context, journal LoadJournal, history lateLoadJournal, op contract.OperationIntent, stream contract.LoadStream, dispatch ...RecordedDispatch) error {
	intent, origin, err := capability.DecodeLoadStart(op)
	c := intent.Controls
	if err != nil {
		return errLoadObservation
	}
	width := time.Duration(c.WindowMS) * time.Millisecond
	grace := time.Duration(c.MaxAgeMS+c.MissingToleranceMS) * time.Millisecond
	deadline := time.Now().Add(width + grace)
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	var last, previous time.Time
	var missing time.Duration
	consume := func(w contract.LoadObservation) error {
		if w.Origin != origin || w.End.Sub(w.Start) != width || w.Start.Before(op.RecordedAt) ||
			w.End.After(op.Deadline) || w.ReceivedAt.Before(w.End) || w.ReceivedAt.After(time.Now()) || !capability.ValidLoadCounts(w) {
			return errLoadObservation
		}
		write, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		// Tolerance permits absent whole windows, never a shift of the
		// sampling grid. Check before writing or requesting another read.
		if !previous.IsZero() && w.Start.Sub(previous)%width != 0 {
			return errLoadObservation
		}
		if w.Start.Before(previous) {
			if w.End.After(previous) || history == nil {
				return errLoadObservation
			}
			if err := history.RecordLateLoadWindow(write, w); err != nil {
				return errors.Join(errLoadObservation, err)
			}
			return nil
		}
		if !previous.IsZero() {
			missing += w.Start.Sub(previous)
		}
		previous = w.End
		if !w.Covered {
			missing += width
		}
		if missing > time.Duration(c.MissingToleranceMS)*time.Millisecond {
			// Preserve the triggering window, but revoke the child before the
			// write. The paired journal would also collect and publish readiness.
			raw := journal
			if paired, ok := journal.(*pairedLoadJournal); ok {
				paired.state.gate.endLoad()
				raw = paired.store
			}
			return errors.Join(errLoadObservation, raw.RecordLoadWindow(write, w))
		}
		if err := journal.RecordLoadWindow(write, w); err != nil {
			return errors.Join(errLoadObservation, err)
		}
		if time.Since(w.End) > grace || !time.Now().Before(deadline) {
			return errLoadObservation
		}
		if !w.Covered {
			return nil
		}
		missing = 0
		if capability.LoadLimitReached(w, c.StopErrorBPS) {
			return errLoadLimit
		}
		if _, paired := journal.(*pairedLoadJournal); !paired && intent.Reader != (contract.ObservationBinding{}) {
			if len(dispatch) != 1 {
				return errLoadObservation
			}
			if err := dispatch[0].CollectWindow(write, intent.Reader, w); err != nil {
				return err
			}
			if time.Since(w.End) > grace || !time.Now().Before(deadline) {
				return errLoadObservation
			}
		}
		last = w.End
		deadline = last.Add(width + grace)
		timer.Reset(time.Until(deadline))
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errLoadObservation
		case w, ok := <-stream.Windows():
			if !ok {
				return errLoadObservation
			}
			if err := consume(w); err != nil {
				return err
			}
		case <-stream.Done():
			if stream.Err() != nil {
				return errors.Join(errLoadObservation, stream.Err())
			}
			// EOF can race a final buffered window. Drain before closing the attempt.
			for {
				select {
				case w, ok := <-stream.Windows():
					if !ok {
						return errLoadObservation
					}
					if err := consume(w); err != nil {
						return err
					}
				default:
					if last.IsZero() || !time.Now().Before(deadline) {
						return errLoadObservation
					}
					return nil
				}
			}
		}
	}
}

// CommitLoad revokes unsafe windows before this write and grants readiness
// only after both the load window and its independent read have committed.
type observedReadinessStore struct {
	loadReadinessStore
	dispatch RecordedDispatch
	binding  contract.ObservationBinding
	controls capability.LoadControls
}

func (s observedReadinessStore) RecordLoadWindow(ctx context.Context, w contract.LoadObservation) error {
	if err := s.loadReadinessStore.RecordLoadWindow(ctx, w); err != nil {
		return err
	}
	if !w.Covered || capability.LoadLimitReached(w, s.controls.StopErrorBPS) {
		return nil
	}
	if time.Since(w.End) >= time.Duration(s.controls.MaxAgeMS)*time.Millisecond {
		return errLoadObservation
	}
	return s.dispatch.readCounter(ctx, s.binding, w, true)
}

// The load stream binds only after start. Readiness alone never permits an intervention.
func sustainLoad(_ context.Context, _ RecordedDispatch, c *trafficRunControl, _, child planner.ExecutionStep) (sustainedLink, error) {
	if c.latencyStep != "" {
		return sustainedLink{}, ErrUnsupportedPlan
	}
	c.latencyStep = child.ID
	return sustainedLink{}, nil
}

func validLoadLink(steps []planner.ExecutionStep, source, child planner.ExecutionStep) bool {
	load := capability.InterventionLoad(steps)
	return load != nil && load.ID == source.ID && capability.RequiresObservedLoad(child.Capability)
}
