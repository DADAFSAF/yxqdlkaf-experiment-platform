package runtime

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestCancellationWithdrawsPermitBeforeCommitAndStopsAfterCommit(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	gate := testStartGate(t, deadline, nil)
	call := authorizeStart(t, gate, "step", "request", deadline, time.Time{})
	worker, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	writing, commit := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-commit:
		default:
			close(commit)
		}
	}()
	submitter := TrafficRuntime{active: &trafficRunControl{gate: gate, stop: stop},
		Store: cancelStoreFixture{write: func(ctx context.Context) (persistence.CancelResult, error) {
			close(writing)
			select {
			case <-commit:
				return persistence.CancelResult{Status: "running", StopRequested: true}, nil
			case <-ctx.Done():
				return persistence.CancelResult{}, ctx.Err()
			}
		}}}
	done := make(chan error, 1)
	go func() {
		_, err := submitter.Cancel(t.Context(), "run", "cancel", persistence.Cancellation{Reason: "operator request"})
		done <- err
	}()
	<-writing
	if err := call.Permit.Claim(t.Context(), call.Identity()); !errors.Is(err, ErrLaunchClosed) {
		t.Fatalf("ordinary permit available during cancellation write: %v", err)
	}
	if worker.Err() != nil {
		t.Fatal("the original process was asked to stop before the request committed")
	}
	close(commit)
	if err := <-done; err != nil || !errors.Is(context.Cause(worker), errRunCancelled) {
		t.Fatalf("committed cancellation did not wake the original worker: %v", err)
	}
}

func TestOutageCancellationKeepsOriginalKeyAndDeadline(t *testing.T) {
	gate := testStartGate(t, time.Now().Add(time.Minute), nil)
	worker, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	control := &trafficRunControl{gate: gate, stop: stop}
	service := TrafficRuntime{active: control, Store: cancelStoreFixture{findErr: driver.ErrBadConn}}
	body := persistence.Cancellation{Reason: "preserve this request"}
	if _, err := service.Cancel(t.Context(), "run", "key", body); !errors.Is(err, ErrCancellationUnconfirmed) {
		t.Fatalf("outage cancellation reported a durable result: %v", err)
	}
	first := *control.outage
	if !errors.Is(context.Cause(worker), errTrafficStorageOutage) || first.request == nil || first.request.requestID == "" {
		t.Fatal("outage cancellation lost its original request or wakeup")
	}
	if _, err := service.Cancel(t.Context(), "run", "key", persistence.Cancellation{Reason: "changed"}); !errors.Is(err, persistence.ErrSubmissionConflict) {
		t.Fatalf("changed reason was accepted: %v", err)
	}
	if _, err := service.Cancel(t.Context(), "run", "another", body); !errors.Is(err, ErrCancellationUnconfirmed) {
		t.Fatalf("additional request was reported as accepted: %v", err)
	}
	if control.outage.request != first.request || !control.outage.stopBy.Equal(first.stopBy) {
		t.Fatal("retry replaced the original request or extended the stop deadline")
	}
}

type cancelStoreFixture struct {
	TrafficStore
	write   func(context.Context) (persistence.CancelResult, error)
	findErr error
	find    func(context.Context) (persistence.CancelResult, error)
}

func (f cancelStoreFixture) FindCancellation(ctx context.Context, _ string, _ string, _ persistence.Cancellation) (persistence.CancelResult, error) {
	if f.find != nil {
		return f.find(ctx)
	}
	if f.findErr != nil {
		return persistence.CancelResult{}, f.findErr
	}
	return persistence.CancelResult{}, sql.ErrNoRows
}

func (f cancelStoreFixture) RequestCancellation(ctx context.Context, _, _, _ string, _ persistence.Cancellation, _ bool) (persistence.CancelResult, error) {
	return f.write(ctx)
}

func TestInvalidCancellationPreservesStartPermit(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	gate := testStartGate(t, deadline, nil)
	call := authorizeStart(t, gate, "step", "request", deadline, time.Time{})
	worker, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	service := TrafficRuntime{active: &trafficRunControl{gate: gate, stop: stop}, Store: cancelStoreFixture{findErr: driver.ErrBadConn}}
	for _, reason := range []string{"bad\x00reason", "invalid\xff"} {
		if _, err := service.Cancel(t.Context(), "run", "key", persistence.Cancellation{Reason: reason}); !errors.Is(err, ErrInvalidCancellation) {
			t.Errorf("invalid cancellation reached storage: %v", err)
		}
	}
	if worker.Err() != nil || call.Permit.Claim(t.Context(), call.Identity()) != nil {
		t.Fatal("invalid cancellation interrupted the original run")
	}
}

func TestCancellationLookupTimeoutPreservesActiveRun(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	gate := testStartGate(t, deadline, nil)
	call := authorizeStart(t, gate, "step", "request", deadline, time.Time{})
	worker, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	control := &trafficRunControl{gate: gate, stop: stop}
	service := TrafficRuntime{active: control, Store: cancelStoreFixture{find: func(ctx context.Context) (persistence.CancelResult, error) {
		<-ctx.Done()
		return persistence.CancelResult{}, ctx.Err()
	}}}
	request, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := service.Cancel(request, "run", "first", persistence.Cancellation{Reason: "timeout before write"})
	if !errors.Is(err, context.DeadlineExceeded) || control.outage != nil || worker.Err() != nil || call.Permit.Claim(t.Context(), call.Identity()) != nil {
		t.Fatalf("request timeout affected active Run: err=%v, worker=%v", err, worker.Err())
	}
}
