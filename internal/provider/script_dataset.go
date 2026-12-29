package provider

import (
	"context"
	"io"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

const scriptDatasetName = "input.jsonl"

type datasetLedger interface {
	artifact.BoundUseReader
	DatasetInput(context.Context, artifact.BoundUse, string) (contract.Ref, error)
}

// Resolve only when Executor stages the protected files, after intent commit.
func scriptDataset(op contract.OperationIntent, producer string, store *artifact.Lifecycle, uses artifact.BoundUseReader) executor.InputFile {
	return executor.InputFile{Name: scriptDatasetName, MaxBytes: capability.ComparisonInputMaxBytes,
		Open: func(ctx context.Context) (io.ReadCloser, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			ledger, ok := uses.(datasetLedger)
			if !ok || store == nil || producer == "" || producer == op.StepKey {
				return nil, artifact.ErrUnavailable
			}
			use := artifact.BoundUse{RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, OperationID: op.OperationID,
				Slot: "dataset", Kind: capability.ComparisonInputRef}
			ref, err := ledger.DatasetInput(ctx, use, producer)
			if err != nil {
				return nil, err
			}
			if !ref.Valid() {
				return nil, artifact.ErrUnavailable
			}
			use.Ref = ref
			return store.OpenBound(ctx, ledger, use)
		}}
}
