package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestRecordedDispatchNeverRepeatsAStartToRetryReceiptStorage(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	gate := testStartGate(t, deadline, nil)
	call := authorizeStart(t, gate, "step", "call", deadline, time.Time{})
	ledger := &testExecutionLedger{callErr: errors.New("call record unavailable")}
	stream := &testLoadStream{}
	router := &countingRouter{stream: stream}
	dispatch := RecordedDispatch{Ledger: ledger, Router: router}
	if _, err := dispatch.Start(t.Context(), call); err == nil || router.starts != 0 {
		t.Fatalf("unregistered call was sent: %v, starts %d", err, router.starts)
	}
	ledger.callErr = nil
	ledger.receiptErr = errors.New("receipt commit not confirmed")
	pending, err := dispatch.Start(t.Context(), call)
	if err == nil || pending.Stored || pending.Fact.StartHandle != "original" || router.starts != 1 {
		t.Fatalf("unconfirmed receipt: %+v, %v, starts %d", pending, err, router.starts)
	}
	ledger.receiptErr = nil
	resolved, err := dispatch.RetryReceipt(t.Context(), pending)
	if err != nil || !resolved.Stored || resolved.Load != stream || router.starts != 1 || ledger.receipts != 2 {
		t.Fatalf("receipt retry sent another start or lost fact: %+v, %v, starts %d", resolved, err, router.starts)
	}
}

func TestReceiptRecoverySeparatesToolFailureFromCommit(t *testing.T) {
	unavailable := errors.New("lookup unavailable")
	for _, tc := range []struct {
		name   string
		lookup error
		writes int
		stored bool
	}{
		{"committed", nil, 1, true},
		{"missing", persistence.ErrReceiptMissing, 2, true},
		{"conflict", persistence.ErrReceiptConflict, 1, false},
		{"unavailable", unavailable, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := &testExecutionLedger{receiptErr: persistence.ErrExecutionWriteUnknown, lookupErr: tc.lookup}
			router := &countingRouter{toolErr: context.DeadlineExceeded}
			d := RecordedDispatch{Ledger: ledger, Router: router}
			deadline := time.Now().Add(time.Minute)
			call := authorizeStart(t, testStartGate(t, deadline, nil), "step", "request", deadline, time.Time{})
			pending, err := d.Start(t.Context(), call)
			if !errors.Is(err, persistence.ErrExecutionWriteUnknown) || pending.Stored {
				t.Fatalf("unexpected start: %v", err)
			}
			ledger.receiptErr = nil
			out, err := d.RetryReceipt(t.Context(), pending)
			if out.Stored != tc.stored || !errors.Is(err, context.DeadlineExceeded) || !tc.stored && !errors.Is(err, tc.lookup) ||
				ledger.lookups != 1 || ledger.receipts != tc.writes || router.starts != 1 || out.Fact != pending.Fact || ledger.checked != pending.Fact {
				t.Fatalf("out=%+v err=%v ledger=%+v starts=%d", out, err, ledger, router.starts)
			}
		})
	}
}

type testExecutionLedger struct {
	lookupErr error
	lookups   int
	checked   contract.ReceiptFact
	ExecutionLedger
	callErr    error
	receiptErr error
	receipts   int
}

func (l *testExecutionLedger) ConfirmReceipt(_ context.Context, f contract.ReceiptFact) error {
	l.lookups++
	l.checked = f
	return l.lookupErr
}
func (l *testExecutionLedger) RecordCall(context.Context, contract.ExecutionCall) error {
	return l.callErr
}

func (l *testExecutionLedger) RecordReceipt(context.Context, contract.ReceiptFact) error {
	l.receipts++
	return l.receiptErr
}

type countingRouter struct {
	toolErr error
	ExecutionRouter
	starts int
	stream contract.LoadStream
}

func (r *countingRouter) Start(_ context.Context, call contract.StartCall) (contract.StartReceipt, error) {
	r.starts++
	return contract.StartReceipt{Load: r.stream, RequestID: call.RequestID, RunID: call.Intent.RunID, AttemptID: call.Intent.AttemptID,
		OperationID: call.Intent.OperationID, Delivery: contract.Dispatched, Handle: "original", ObservedAt: time.Now()}, r.toolErr
}
