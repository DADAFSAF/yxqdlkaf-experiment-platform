package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

func bindComparisonIntent(payload json.RawMessage, inputs map[string]contract.Ref) ([]byte, error) {
	var intent capability.ComparisonIntent
	if err := json.Unmarshal(payload, &intent); err != nil {
		return nil, err
	}
	left, right := inputs["left"], inputs["right"]
	if len(inputs) != 2 || !left.Valid() || !right.Valid() || intent.Left != nil || intent.Right != nil {
		return nil, errors.New("comparison requires two resolved inputs and an unbound frozen intent")
	}
	intent.Left, intent.Right = &left, &right
	return json.Marshal(intent)
}

func (r *TrafficRuntime) collectComparison(ctx context.Context, intent contract.OperationIntent, ref executor.ProcessRef, result *persistence.TrafficCompletion) error {
	record, counts, err := r.ComparisonCollector.Collect(ctx, intent, ref)
	if errors.Is(err, provider.ErrInvalidComparisonResult) {
		result.FailureCode = "comparison_output_invalid"
		return nil
	}
	if err != nil {
		return fmt.Errorf("original comparison result remains unconfirmed: %w", err)
	}
	result.Output, result.Slot, result.Comparison = record.Ref, "result", &counts
	return nil
}
