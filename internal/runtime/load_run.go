package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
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
		journal = &pairedLoadJournal{store: store, state: state}
	}
	if err := observeLoad(ctx, journal, op, stream); err != nil {
		return err
	}
	return session.Wait(ctx)
}

func observeLoad(ctx context.Context, journal LoadJournal, op contract.OperationIntent, stream contract.LoadStream) error {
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
		if w.Origin != origin || w.End.Sub(w.Start) != width || w.Start.Before(previous) || w.Start.Before(op.RecordedAt) ||
			w.End.After(op.Deadline) || w.ReceivedAt.Before(w.End) || w.ReceivedAt.After(time.Now()) || !capability.ValidLoadCounts(w) {
			return errLoadObservation
		}
		write, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		if err := journal.RecordLoadWindow(write, w); err != nil {
			return errors.Join(errLoadObservation, err)
		}
		if !previous.IsZero() {
			missing += w.Start.Sub(previous)
		}
		previous = w.End
		if !w.Covered {
			missing += width
		}
		if missing > time.Duration(c.MissingToleranceMS)*time.Millisecond || time.Since(w.End) > grace || !time.Now().Before(deadline) {
			return errLoadObservation
		}
		if !w.Covered {
			return nil
		}
		missing = 0
		if capability.LoadLimitReached(w, c.StopErrorBPS) {
			return errLoadLimit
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
