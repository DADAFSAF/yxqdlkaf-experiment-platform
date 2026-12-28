package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

const (
	trafficStorageProbeInterval = time.Second
	trafficStorageProbeBudget   = 750 * time.Millisecond
	trafficStopBudget           = 14 * time.Second
)

var errTrafficStorageOutage = errors.New("traffic execution storage interrupted")

type storageProber interface {
	CheckTrafficStorage(context.Context) error
}

type outageCancellation struct {
	key, requestID string
	body           persistence.Cancellation
}

type trafficStorageOutage struct {
	stopBy     time.Time
	request    *outageCancellation
	reconciled bool
}

// enterStorageOutage runs with c.mu held. The original deadline never extends.
func (c *trafficRunControl) enterStorageOutage(stopBy time.Time) {
	if c.outage != nil {
		return
	}
	if stopBy.IsZero() {
		stopBy = time.Now().Add(trafficStopBudget)
	}
	c.outage = &trafficStorageOutage{stopBy: stopBy}
	c.unconfirmed = true
	c.gate.Close()
	c.stop(errTrafficStorageOutage)
}

func (c *trafficRunControl) rememberOutageCancellation(key string, body persistence.Cancellation, requestID string) error {
	original := c.outage.request
	if original == nil {
		if requestID == "" {
			requestID = recordingID()
		}
		c.outage.request = &outageCancellation{key: key, requestID: requestID, body: body}
	} else if original.key == key && original.body != body {
		return persistence.ErrSubmissionConflict
	}
	return ErrCancellationUnconfirmed
}

func (r *TrafficRuntime) watchTrafficStorage(ctx context.Context, control *trafficRunControl) {
	prober, ok := r.Store.(storageProber)
	if !ok {
		return
	}
	tick := time.NewTicker(trafficStorageProbeInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		probe, cancel := context.WithTimeout(ctx, trafficStorageProbeBudget)
		err := prober.CheckTrafficStorage(probe)
		cancel()
		if ctx.Err() == nil && persistence.StorageInterrupted(err) {
			control.mu.Lock()
			if ctx.Err() == nil {
				control.enterStorageOutage(time.Time{})
			}
			control.mu.Unlock()
			return
		}
	}
}

func (r *TrafficRuntime) reconcileStorage(control *trafficRunControl, stop *unrecordedStop) error {
	for {
		control.mu.Lock()
		outage := control.outage
		if outage == nil || (outage.reconciled && stop == nil) {
			control.mu.Unlock()
			return nil
		}
		if err := r.Parent.Err(); err != nil {
			control.mu.Unlock()
			return err
		}
		attempt, cancel := context.WithTimeout(r.Parent, 2*time.Second)
		err := r.restoreStorageFacts(attempt, control, outage, stop)
		cancel()
		control.mu.Unlock()
		if err == nil {
			return nil
		}
		if !persistence.StorageInterrupted(err) {
			return err
		}
		timer := time.NewTimer(trafficStorageProbeInterval)
		select {
		case <-r.Parent.Done():
			timer.Stop()
			return r.Parent.Err()
		case <-timer.C:
		}
	}
}

func (r *TrafficRuntime) restoreStorageFacts(ctx context.Context, control *trafficRunControl, outage *trafficStorageOutage, stop *unrecordedStop) error {
	if prober, ok := r.Store.(storageProber); ok {
		if err := prober.CheckTrafficStorage(ctx); err != nil {
			return err
		}
	}
	// Another branch may already have restored the Run. This receipt still
	// belongs to its own operation and cannot clear a later cancellation fence.
	if outage.reconciled {
		if stop != nil {
			return r.Dispatch.backfillStop(ctx, *stop)
		}
		return nil
	}
	if request := outage.request; request != nil {
		result, err := r.Store.RequestCancellation(ctx, control.gate.runID, request.key, request.requestID, request.body, true)
		switch {
		case errors.Is(err, persistence.ErrSubmissionConflict):
			outage.request = nil
		case err != nil:
			return err
		default:
			control.applyCancellation(result)
		}
	}
	if stop != nil {
		if err := r.Dispatch.backfillStop(ctx, *stop); err != nil {
			return err
		}
	}
	outage.reconciled = true
	control.unconfirmed = false
	return nil
}

func (r *TrafficRuntime) finishTrafficProcess(ctx context.Context, control *trafficRunControl, call contract.ControlCall, intent contract.OperationIntent, original DispatchOutcome) (DispatchOutcome, error) {
	control.mu.Lock()
	outage := control.outage
	if outage != nil {
		call.Deadline = minTime(call.Deadline, outage.stopBy)
	}
	control.mu.Unlock()
	if outer, ok := ctx.Deadline(); ok {
		call.Deadline = minTime(call.Deadline, outer)
	}
	if call.CleanupDeadline.IsZero() || outage != nil {
		call.CleanupDeadline = call.Deadline
	}
	var reply DispatchOutcome
	var err error
	if outage == nil {
		reply, err = r.Dispatch.Control(ctx, call)
		if reply.Stored || !persistence.StorageInterrupted(err) {
			return reply, err
		}
		control.mu.Lock()
		control.enterStorageOutage(call.Deadline)
		control.mu.Unlock()
	}
	if reply.Fact.ResultID != "" {
		if err := r.reconcileStorage(control, &unrecordedStop{fact: reply.Fact}); err != nil {
			return reply, err
		}
		reply.Stored = true
		return reply, nil
	}
	if call.Action != contract.ActionStop && outage != nil {
		call.Action = contract.ActionStop
	}
	if call.Action != contract.ActionStop {
		// The ordinary inspect was never forwarded. Use a distinct stop identity.
		call.RequestID = recordingID()
		call.Action = contract.ActionStop
	}
	stop, err := r.Dispatch.stopDuringOutage(ctx, call, intent, original)
	if stop.fact.ResultID == "" {
		return DispatchOutcome{}, err
	}
	if err := r.reconcileStorage(control, &stop); err != nil {
		return DispatchOutcome{}, err
	}
	return DispatchOutcome{Fact: stop.fact, Stored: true}, err
}
