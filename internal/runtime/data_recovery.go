package runtime

import (
	"context"
	"errors"
	"io"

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

type publicationRecovery struct {
	slot    string
	kind    contract.Ref
	collect func(TrafficRecovery, context.Context, contract.OperationIntent, executor.ProcessRef) error
	verify  func(context.Context, io.Reader, planner.ExecutionStep, int, *persistence.TrafficCompletion) error
}

var datasetRecovery = publicationRecovery{
	slot: "dataset", kind: capability.ComparisonInputRef,
	collect: func(r TrafficRecovery, ctx context.Context, op contract.OperationIntent, ref executor.ProcessRef) error {
		_, _, err := r.GeneratorCollector.Collect(ctx, op, ref)
		return err
	},
	verify: func(ctx context.Context, reader io.Reader, step planner.ExecutionStep, reported int, c *persistence.TrafficCompletion) error {
		coverage, err := provider.ReadPublishedDataset(ctx, reader, step.Intent, reported)
		c.Coverage = &coverage
		if coverage.Verified < coverage.Requested {
			c.FailureCode = "generated_partial"
		}
		return err
	},
}
var comparisonRecovery = publicationRecovery{
	slot: "result", kind: capability.ComparisonResultRef,
	collect: func(r TrafficRecovery, ctx context.Context, op contract.OperationIntent, ref executor.ProcessRef) error {
		_, _, err := r.ComparisonCollector.Collect(ctx, op, ref)
		return err
	},
	verify: func(_ context.Context, reader io.Reader, step planner.ExecutionStep, _ int, c *persistence.TrafficCompletion) error {
		counts, err := provider.ReadPublishedComparison(reader, step.Intent)
		c.Comparison = &counts
		return err
	},
}

func (p publicationRecovery) recover(r TrafficRecovery, ctx context.Context, a contract.RecoveryAttempt, step planner.ExecutionStep, c *persistence.TrafficCompletion, requirePublication bool) error {
	if !a.Reclaimed {
		return r.recoverAttempt(ctx, a, c)
	}
	store, ok := r.Store.(dataPublicationStore)
	if !ok || r.Lifecycle == nil || !recordedHandle(a) || !a.Reclaimed || a.RunID != c.RunID || a.StepKey != step.ID ||
		a.BindingDigest != step.Binding.ContractDigest || a.Provider != step.Binding.ProviderImplementation || a.Executor != step.Binding.ExecutorImplementation {
		return persistence.ErrReceiptConflict
	}
	slot, kind := p.slot, p.kind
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
		err = p.collect(r, ctx, op, ref)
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
	err = p.verify(ctx, reader, step, reported, c)
	if err := errors.Join(err, reader.Close(), ctx.Err()); err != nil {
		return err
	}
	return r.releaseOriginal(a)
}
