package integration_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

type uncertainCollection struct{ runtime.ExecutionLedger }

func (uncertainCollection) RecordCollection(context.Context, contract.CollectCall) error {
	return errors.New("commit unconfirmed")
}
func (uncertainCollection) FinishCollection(context.Context, contract.CollectCall, contract.CollectReceipt) error {
	panic("unexpected receipt")
}

type unexpectedReader struct{ runtime.ExecutionRouter }

func (unexpectedReader) Collect(context.Context, contract.CollectCall) (contract.CollectReceipt, error) {
	panic("uncommitted read")
}

func TestCollectRequiresCommittedIdentity(t *testing.T) {
	d := runtime.RecordedDispatch{Ledger: uncertainCollection{}, Router: unexpectedReader{}}
	w := contract.LoadObservation{Start: time.Now().Add(-time.Second), End: time.Now(), Origin: contract.LoadOrigin{RunID: "run", StepKey: "step", AttemptID: "attempt", OperationID: "original"}}
	if d.CollectWindow(context.Background(), contract.ObservationBinding{BudgetMS: 200}, w) == nil {
		t.Fatal("unconfirmed collection must fail closed")
	}
}
