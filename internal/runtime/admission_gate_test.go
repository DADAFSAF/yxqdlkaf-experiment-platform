package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestRecoveryKeepsNewIntakeClosedUntilOriginalRecordsCleared(t *testing.T) {
	gate := &AdmissionGate{}
	if _, err := gate.Acquire("new"); !errors.Is(err, ErrRecoveryPending) {
		t.Fatalf("intake started before recovery: %v", err)
	}
	storeErr := errors.New("database offline")
	if _, err := gate.Refresh(t.Context(), recoveryReader(func(context.Context) ([]contract.RecoveryRun, error) {
		return nil, storeErr
	})); !errors.Is(err, storeErr) {
		t.Fatalf("missing store error: %v", err)
	}
	pending, err := gate.Refresh(t.Context(), recoveryReader(func(context.Context) ([]contract.RecoveryRun, error) {
		return []contract.RecoveryRun{
			{RunID: "first", Attempts: []contract.RecoveryAttempt{{OperationID: "old-original"}}},
			{RunID: "second", UnreleasedResources: true},
		}, nil
	}))
	if err != nil || len(pending) != 2 || pending[0].Attempts[0].OperationID != "old-original" {
		t.Fatalf("recovery lost original identities: %+v, %v", pending, err)
	}
	if _, err := gate.Acquire("new"); !errors.Is(err, ErrRecoveryPending) {
		t.Fatalf("intake opened despite unresolved records: %v", err)
	}
	gate.SetPaused(true)
	if _, err := gate.Refresh(t.Context(), recoveryReader(noRecovery)); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Acquire("new"); !errors.Is(err, ErrIntakePaused) {
		t.Fatalf("recovery ignored administrative pause: %v", err)
	}
	gate.SetPaused(false)
	first, err := gate.Acquire("new")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Acquire("second"); !errors.Is(err, ErrRunSlotBusy) {
		t.Fatalf("single-run admission violated: %v", err)
	}
	if !gate.ReleaseConfirmed(first) {
		t.Fatal("original owner failed to release")
	}
	second, err := gate.Acquire("second")
	if err != nil {
		t.Fatal(err)
	}
	if gate.ReleaseConfirmed(first) || !gate.ReleaseConfirmed(second) {
		t.Fatal("late release cleared the wrong slot")
	}
}

func TestLateRecoverySnapshotCannotReopenIntake(t *testing.T) {
	gate := &AdmissionGate{}
	started := make(chan struct{})
	finish := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := gate.Refresh(t.Context(), recoveryReader(func(ctx context.Context) ([]contract.RecoveryRun, error) {
			close(started)
			select {
			case <-finish:
				return nil, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}))
		result <- err
	}()
	<-started
	gate.Invalidate()
	close(finish)
	if err := <-result; !errors.Is(err, ErrRecoveryPending) {
		t.Fatalf("stale snapshot accepted: %v", err)
	}
	if _, err := gate.Acquire("new"); !errors.Is(err, ErrRecoveryPending) {
		t.Fatalf("stale snapshot opened intake: %v", err)
	}
}

type recoveryReader func(context.Context) ([]contract.RecoveryRun, error)

func (f recoveryReader) RecoverySnapshot(ctx context.Context) ([]contract.RecoveryRun, error) {
	return f(ctx)
}

func noRecovery(context.Context) ([]contract.RecoveryRun, error) { return nil, nil }
