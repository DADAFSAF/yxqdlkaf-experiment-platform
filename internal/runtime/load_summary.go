package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

type loadPublicationStore interface {
	RecordLoadPublication(context.Context, contract.OperationIntent, artifact.Record) error
	OriginalLoadSummary(context.Context, contract.RecoveryAttempt) (artifact.Record, bool, error)
}

// Keep a read hold until the durable proof is confirmed. After the hold ends,
// the unfinished producer Run protects the version through terminal commit.
func verifyLoadSummary(ctx context.Context, lifecycle *artifact.Lifecycle, ledger loadPublicationStore, op contract.OperationIntent, rec artifact.Record) (provider.K6Summary, io.Closer, error) {
	var empty provider.K6Summary
	if lifecycle == nil || ledger == nil || rec.Identity != (artifact.PublicationIdentity{AttemptID: op.AttemptID, OutputSlot: "summary"}) ||
		rec.Kind != (contract.Ref{ID: "load-summary", Version: "v1"}) {
		return empty, nil, artifact.ErrIntegrity
	}
	reader, err := lifecycle.OpenPublished(ctx, rec)
	if err != nil {
		return empty, nil, fmt.Errorf("verify published load summary: %w", err)
	}
	summary, err := provider.ReadK6Summary(reader, op)
	if err == nil {
		err = ledger.RecordLoadPublication(ctx, op, rec)
		if errors.Is(err, persistence.ErrExecutionWriteUnknown) {
			err = ledger.RecordLoadPublication(ctx, op, rec)
		}
	}
	if err != nil {
		return empty, nil, errors.Join(err, reader.Close())
	}
	return summary, reader, nil
}

// finishLoadSummary runs after reclamation of the writer. On an uncertain
// publication or ledger write the original workspace must remain intact.
func (r *TrafficRuntime) finishLoadSummary(ctx context.Context, op contract.OperationIntent, ref executor.ProcessRef, result *persistence.TrafficCompletion, release func() error) error {
	rec, _, err := r.LoadCollector.Collect(ctx, op, ref)
	if err != nil {
		return fmt.Errorf("original load summary remains unconfirmed: %w", err)
	}
	ledger, _ := r.Store.(loadPublicationStore)
	summary, hold, err := verifyLoadSummary(ctx, r.Lifecycle, ledger, op, rec)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, hold.Close())
	}
	if err := errors.Join(release(), hold.Close()); err != nil {
		return err
	}
	result.Output, result.Slot = rec.Ref, "summary"
	if summary.Starts == nil || *summary.Starts == 0 {
		result.FailureCode = "load_starts_unverified"
	}
	return nil
}

// Recover only the original evidence. A summary does not reconstruct live
// observations or turn the interrupted step into a successful one.
func (r TrafficRecovery) recoverLoadSummary(ctx context.Context, a contract.RecoveryAttempt, step planner.ExecutionStep, result *persistence.TrafficCompletion) error {
	ledger, ok := r.Store.(loadPublicationStore)
	if !ok || !recordedHandle(a) || !a.Reclaimed || step.Binding.ContractDigest != a.BindingDigest || step.Binding.ProviderImplementation != a.Provider ||
		step.Binding.ExecutorImplementation != a.Executor {
		return persistence.ErrReceiptConflict
	}
	op := contract.OperationIntent{RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID, OperationID: a.OperationID,
		Action: contract.ActionStart, BindingDigest: a.BindingDigest, Payload: step.Intent}
	rec, required, err := ledger.OriginalLoadSummary(ctx, a)
	if required && errors.Is(err, artifact.ErrNotIndexed) && r.LoadCollector.Executor != nil {
		ref := executor.ProcessRef{RunID: a.RunID, AttemptID: a.AttemptID, OperationID: a.OperationID, Handle: a.Handle}
		rec, _, err = r.LoadCollector.Collect(ctx, op, ref)
	}
	if err != nil || !required {
		return err
	}
	_, hold, err := verifyLoadSummary(ctx, r.Lifecycle, ledger, op, rec)
	if err != nil {
		return err
	}
	if err := hold.Close(); err != nil {
		return err
	}
	result.Output, result.Slot = rec.Ref, "summary"
	return nil
}
