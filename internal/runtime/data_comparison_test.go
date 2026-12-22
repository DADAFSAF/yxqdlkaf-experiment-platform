package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

const frozenComparisonPayload = `{"mapping":{"keys":[{"left":"key","right":"key","type":"string"}]}}`

func TestBindComparisonUsesResolvedInputs(t *testing.T) {
	left := contract.Ref{ID: "expected", Version: "3"}
	right := contract.Ref{ID: "actual", Version: "4"}
	input := map[string]contract.Ref{"left": left, "right": right}
	data, err := bindComparisonIntent([]byte(frozenComparisonPayload), input)
	if err != nil {
		t.Fatal(err)
	}
	var op capability.ComparisonIntent
	if err := json.Unmarshal(data, &op); err != nil || op.Left == nil || *op.Left != left || op.Right == nil || *op.Right != right {
		t.Fatalf("wrong original inputs: %+v %v", op, err)
	}
	if _, err := bindComparisonIntent(data, input); err == nil {
		t.Fatal("accepted prebound operation as a frozen plan")
	}
	delete(input, "right")
	if _, err := bindComparisonIntent([]byte(frozenComparisonPayload), input); err == nil {
		t.Fatal("accepted incomplete inputs")
	}
}

type comparisonTestWorkspace struct {
	body string
	err  error
}

func (w comparisonTestWorkspace) OpenOutput(context.Context, executor.ProcessRef, string) (io.ReadCloser, error) {
	if w.err != nil {
		return nil, w.err
	}
	return io.NopCloser(strings.NewReader(w.body)), nil
}

type comparisonTestPublisher struct{}

func (comparisonTestPublisher) Publish(context.Context, artifact.PublicationSpec, io.Reader, int64) (artifact.Record, error) {
	return artifact.Record{Ref: contract.Ref{ID: "difference", Version: "1"}}, nil
}

func TestComparisonCollectionKeepsResultAndDistinguishesReadFailure(t *testing.T) {
	const body = `{"summary":{"left_rows":1,"right_rows":0,"left_invalid_key_rows":0,"right_invalid_key_rows":0,"missing_keys":1,
  "extra_keys":0,"pending_keys":0,"left_duplicate_keys":0,"right_duplicate_keys":0,"left_extra_duplicate_rows":0,
  "right_extra_duplicate_rows":0,"field_compared_keys":0,"field_difference_keys":0,"field_difference_items":0},
  "key_mapping":[{"left":"key","right":"key","type":"string"}],"invalid_key_lines":{"left":[],"right":[]},
  "differences":[{"key":["B"],"left_rows":1,"right_rows":0,"presence":"missing"}]}`
	input := map[string]contract.Ref{"left": {ID: "expected", Version: "1"}, "right": {ID: "actual", Version: "1"}}
	data, err := bindComparisonIntent([]byte(frozenComparisonPayload), input)
	if err != nil {
		t.Fatal(err)
	}
	op := contract.OperationIntent{RunID: "run", AttemptID: "attempt", OperationID: "op", Payload: data}
	ref := executor.ProcessRef{RunID: "run", AttemptID: "attempt", OperationID: "op", Handle: "original"}
	service := TrafficRuntime{ComparisonCollector: provider.ComparisonCollector{Artifacts: comparisonTestPublisher{}}}
	var result persistence.TrafficCompletion
	service.ComparisonCollector.Executor = comparisonTestWorkspace{body: body}
	if err := service.collectComparison(t.Context(), op, ref, &result); err != nil || result.Comparison == nil || result.Comparison.Missing != 1 ||
		result.Slot != "result" || result.Output.ID != "difference" || result.FailureCode != "" {
		t.Fatalf("unexpected original result: %+v %v", result, err)
	}
	result = persistence.TrafficCompletion{}
	service.ComparisonCollector.Executor = comparisonTestWorkspace{err: fs.ErrNotExist}
	if err := service.collectComparison(t.Context(), op, ref, &result); err != nil || result.FailureCode != "comparison_output_invalid" || result.Output.Valid() {
		t.Fatalf("missing output must be recorded as invalid: %+v %v", result, err)
	}
	offline := errors.New("storage unavailable")
	result = persistence.TrafficCompletion{}
	service.ComparisonCollector.Executor = comparisonTestWorkspace{err: offline}
	if err := service.collectComparison(t.Context(), op, ref, &result); !errors.Is(err, offline) || result.FailureCode != "" {
		t.Fatalf("unresolved output read must not record definitive result: %+v %v", result, err)
	}
}
