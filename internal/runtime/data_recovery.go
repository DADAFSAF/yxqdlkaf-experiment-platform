package runtime

import (
	"context"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

func reviewedDataRun(run contract.RecoveryRun) bool {
	if run.UnreleasedResources || len(run.Attempts) == 0 {
		return false
	}
	for _, a := range run.Attempts {
		if a.RunID != run.RunID || a.Executor != (contract.Ref{ID: capability.NativeExecutor, Version: "v1"}) || !a.Reclaimed || !recordedHandle(a) || a.Provider.Version != "v1" || (a.Provider.ID != capability.GeneratorImplementation && a.Provider.ID != capability.ComparisonImplementation) {
			return false
		}
	}
	return true
}

type dataPublicationStore interface {
	DataExitPayload(context.Context, contract.RecoveryAttempt) ([]byte, bool, error)
	OriginalDataOutput(context.Context, contract.RecoveryAttempt, string) (artifact.Record, int, error)
}

func (r TrafficRecovery) recoverData(ctx context.Context, a contract.RecoveryAttempt, step planner.ExecutionStep, c *persistence.TrafficCompletion, requirePublication bool) error {
	store, ok := r.Store.(dataPublicationStore)
	if !ok || r.Lifecycle == nil || !recordedHandle(a) || !a.Reclaimed || a.RunID != c.RunID || a.StepKey != step.ID ||
		a.BindingDigest != step.Binding.ContractDigest || a.Provider != step.Binding.ProviderImplementation || a.Executor != step.Binding.ExecutorImplementation {
		return persistence.ErrReceiptConflict
	}
	slot, kind := "result", capability.ComparisonResultRef
	if step.Capability == capability.GeneratorRef {
		slot, kind = "dataset", capability.ComparisonInputRef
	}
	rec, reported, err := store.OriginalDataOutput(ctx, a, slot)
	if errors.Is(err, artifact.ErrNotIndexed) {
		payload, normal, checkErr := store.DataExitPayload(ctx, a)
		if checkErr != nil {
			return checkErr
		}
		if !normal {
			if requirePublication {
				return persistence.ErrReceiptConflict
			}
			return r.recoverAttempt(ctx, a, c)
		}
		ref := executor.ProcessRef{RunID: a.RunID, AttemptID: a.AttemptID, OperationID: a.OperationID, Handle: a.Handle}
		op := contract.OperationIntent{RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID, OperationID: a.OperationID, Action: contract.ActionStart, BindingDigest: a.BindingDigest, Payload: payload}
		if step.Capability == capability.GeneratorRef {
			_, _, err = r.GeneratorCollector.Collect(ctx, op, ref)
		} else {
			_, _, err = r.ComparisonCollector.Collect(ctx, op, ref)
		}
		if err != nil {
			return err
		}
		rec, reported, err = store.OriginalDataOutput(ctx, a, slot)
	}
	if err != nil {
		return err
	}
	if rec.Kind != kind || rec.Identity != (artifact.PublicationIdentity{AttemptID: a.AttemptID, OutputSlot: slot}) {
		return artifact.ErrIntegrity
	}
	reader, err := r.Lifecycle.OpenPublished(ctx, rec)
	if err != nil {
		return err
	}
	c.Output, c.Slot, c.FailureCode = rec.Ref, slot, ""
	if step.Capability == capability.GeneratorRef {
		coverage, readErr := provider.ReadPublishedDataset(ctx, reader, step.Intent, reported)
		err = readErr
		c.Coverage = &coverage
		if coverage.Verified < coverage.Requested {
			c.FailureCode = "generated_partial"
		}
	} else {
		counts, readErr := provider.ReadPublishedComparison(reader, step.Intent)
		err = readErr
		c.Comparison = &counts
	}
	if err := errors.Join(err, reader.Close()); err != nil {
		return err
	}
	return r.releaseOriginal(a)
}
