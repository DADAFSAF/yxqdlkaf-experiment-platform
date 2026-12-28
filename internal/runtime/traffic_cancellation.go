package runtime

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

var (
	// ErrInvalidCancellation means the request lacks a Run, key or reason.
	ErrInvalidCancellation = errors.New("invalid cancellation request")
	// ErrCancellationUnconfirmed means ordinary starts are closed while storage is checked.
	ErrCancellationUnconfirmed = errors.New("cancellation could not be confirmed")
	errRunCancelled            = errors.New("original run cancellation committed")
)

type trafficRunControl struct {
	overlap     *captureOverlap
	latencyStep string
	readyEvents chan<- stepResult
	readiness   map[string]string
	mu          sync.Mutex
	gate        *StartGate
	stop        context.CancelCauseFunc
	cancelled   bool
	unconfirmed bool
	outage      *trafficStorageOutage
}

func (c *trafficRunControl) decision() (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.unconfirmed {
		return false, ErrCancellationUnconfirmed
	}
	return c.cancelled, nil
}

// ValidCancellationReason checks the original text before closing the launch gate.
func ValidCancellationReason(reason string) bool {
	return len(reason) <= 1024 && strings.TrimSpace(reason) != "" && validStopText(reason)
}

func validStopText(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

// Cancel closes ordinary launch before saving an effective cancellation.
// Only a committed request wakes the worker to stop the original operation.
func (r *TrafficRuntime) Cancel(ctx context.Context, runID, key string, body persistence.Cancellation) (persistence.CancelResult, error) {
	if runID == "" || len(key) > 256 || strings.TrimSpace(key) == "" ||
		!validStopText(runID) || !validStopText(key) || !ValidCancellationReason(body.Reason) {
		return persistence.CancelResult{}, ErrInvalidCancellation
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return persistence.CancelResult{}, err
	}
	if pending := r.pending; pending != nil && pending.slot.RunID() == runID {
		// Discard a concurrent lookup that may have read the old stop flag.
		pending.revision++
		return r.Store.RequestCancellation(ctx, runID, key, recordingID(), body, true)
	}
	active := r.active
	if active == nil || active.gate.runID != runID {
		return r.Store.RequestCancellation(ctx, runID, key, recordingID(), body, false)
	}

	active.mu.Lock()
	defer active.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return persistence.CancelResult{}, err
	}
	if active.outage != nil && !active.outage.reconciled {
		return persistence.CancelResult{}, active.rememberOutageCancellation(key, body, "")
	}
	result, err := r.Store.FindCancellation(ctx, runID, key, body)
	if err == nil {
		active.applyCancellation(result)
		return result, nil
	}
	// The pre-write lookup cannot make a new cancellation durable. A
	// caller timeout here must not close the active Run's launch gate.
	if callerErr := ctx.Err(); callerErr != nil {
		return result, callerErr
	}
	if persistence.StorageInterrupted(err) {
		active.enterStorageOutage(time.Time{})
		return persistence.CancelResult{}, active.rememberOutageCancellation(key, body, "")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	active.gate.Close()
	requestID := recordingID()
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
	result, err = r.Store.RequestCancellation(writeCtx, runID, key, requestID, body, true)
	cancel()
	uncertain := errors.Is(err, persistence.ErrExecutionWriteUnknown)
	if errors.Is(err, persistence.ErrExecutionWriteUnknown) {
		verifyCtx, verifyCancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		result, err = r.Store.FindCancellation(verifyCtx, runID, key, body)
		verifyCancel()
	}
	if err != nil {
		if persistence.StorageInterrupted(err) || uncertain && errors.Is(err, sql.ErrNoRows) {
			active.enterStorageOutage(time.Time{})
			return persistence.CancelResult{}, active.rememberOutageCancellation(key, body, requestID)
		}
		active.unconfirmed = true
		return persistence.CancelResult{}, errors.Join(ErrCancellationUnconfirmed, err)
	}
	active.applyCancellation(result)
	return result, nil
}

func (c *trafficRunControl) applyCancellation(result persistence.CancelResult) {
	c.unconfirmed = false
	if result.StopRequested && !result.Terminal() {
		c.gate.Close()
		c.cancelled = true
		c.stop(errRunCancelled)
	}
}
