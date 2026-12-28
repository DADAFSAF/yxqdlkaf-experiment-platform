package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

// The two revisions run this exact test with their respective production code.
func TestArchitectureReceiptLoss(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	call, err := testStartGate(t, deadline, nil).Authorize(ConfirmedIntent{operation: contract.OperationIntent{
		RunID: "run", StepKey: "record", AttemptID: "attempt-record", OperationID: "op-record", Action: contract.ActionStart,
		Provider: contract.Ref{ID: "tool", Version: "v1"}, Executor: contract.Ref{ID: "local-process", Version: "v1"}, BindingDigest: "frozen", Deadline: deadline,
	}}, "start", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	key := dispatch.Binding{Provider: call.Intent.Provider, Executor: call.Intent.Executor, Digest: call.Intent.BindingDigest}
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	sends, tasks := 0, 0
	operation := ""
	router, err := dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{key: {Start: testStarter(func(ctx context.Context, c contract.StartCall) (contract.StartReceipt, error) {
		sends++
		return pool.Start(ctx, c, func(context.Context) (executor.PreparedLaunch, error) {
			return func(context.Context) (executor.LaunchResult, error) {
				tasks++
				operation = c.Intent.OperationID
				return executor.LaunchResult{Delivery: contract.Dispatched, Handle: "native"}, nil
			}, nil
		})
	})}}, func(context.Context, contract.OperationIntent, contract.ExecutionCall) error { return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	ledger := &testExecutionLedger{receiptErr: errors.New("lost commit response")}
	d := RecordedDispatch{Ledger: ledger, Router: router}
	pending, err := d.Start(t.Context(), call)
	if err == nil || pending.Stored || pending.Fact.StartHandle != "native" {
		t.Fatalf("unexpected start %v %v", pending, err)
	}
	ledger.receiptErr = nil
	result, err := d.RetryReceipt(t.Context(), pending)
	if err != nil || !result.Stored || result.Fact != pending.Fact || operation != call.Intent.OperationID || sends != 1 || tasks != 1 || ledger.receipts != 2 {
		t.Fatalf("wrong retry %+v sends=%d tasks=%d err=%v", result, sends, tasks, err)
	}
	attempt := contract.RecoveryAttempt{OperationType: "start", RunID: call.Intent.RunID, StepKey: "record", AttemptID: call.Intent.AttemptID, OperationID: operation, Handle: result.Fact.StartHandle, StartRecorded: true, Reclaimed: true, Provider: key.Provider, Executor: key.Executor, BindingDigest: key.Digest}
	pendingRuns := []contract.RecoveryRun{{RunID: attempt.RunID, PlanID: "plan", Status: "running", TerminalIncomplete: true, Attempts: []contract.RecoveryAttempt{attempt}}}
	store := &trafficRecoveryFixture{}
	releases := 0
	recovery := TrafficRecovery{Store: store, Plans: store, ReleaseOriginal: func(a contract.RecoveryAttempt) error {
		if a.OperationID != operation || a.AttemptID != attempt.AttemptID || a.Handle != "native" {
			t.Fatal("wrong original identity")
		}
		releases++
		if releases == 1 {
			return errors.New("still running")
		}
		return nil
	}}
	if err := recovery.Sweep(t.Context(), pendingRuns); err == nil || store.finished {
		t.Fatal("uncertain release closed the run")
	}
	if err := recovery.Sweep(t.Context(), pendingRuns); err != nil || !store.finished || releases != 2 {
		t.Fatalf("release failed %v calls=%d", err, releases)
	}
	t.Logf("ARCH_FACT sends=%d tasks=%d operation=%s handle=%s receipt_writes=%d release_attempts=%d finished=%t", sends, tasks, operation, result.Fact.StartHandle, ledger.receipts, releases, store.finished)
}
