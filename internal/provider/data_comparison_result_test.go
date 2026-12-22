package provider

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

type comparisonWorkspace struct {
	t         *testing.T
	original  executor.ProcessRef
	body      string
	reads     int
	published artifact.PublicationSpec
}

func (w *comparisonWorkspace) OpenOutput(_ context.Context, ref executor.ProcessRef, file string) (io.ReadCloser, error) {
	w.t.Helper()
	w.reads++
	if ref != w.original || file != comparisonOutput {
		w.t.Fatalf("wrong output identity: %v %s", ref, file)
	}
	return io.NopCloser(strings.NewReader(w.body)), nil
}

func (w *comparisonWorkspace) Publish(_ context.Context, spec artifact.PublicationSpec, reader io.Reader, limit int64) (artifact.Record, error) {
	w.t.Helper()
	w.published = spec
	raw, err := io.ReadAll(reader)
	if err != nil || string(raw) != w.body || limit != maxComparisonOutput {
		w.t.Fatalf("unexpected publication input: %v", err)
	}
	return artifact.Record{Ref: contract.Ref{ID: "diff", Version: "1"}}, nil
}

func TestComparisonCollectorPublishesOnlyConsistentOriginalOutput(t *testing.T) {
	const body = `{
  "summary":{"left_rows":3,"right_rows":3,"left_invalid_key_rows":0,"right_invalid_key_rows":0,
  "missing_keys":1,"extra_keys":0,"pending_keys":0,"left_duplicate_keys":0,"right_duplicate_keys":1,
  "left_extra_duplicate_rows":0,"right_extra_duplicate_rows":1,"field_compared_keys":1,
  "field_difference_keys":0,"field_difference_items":0},
  "key_mapping":[{"left":"id","right":"id","type":"integer"}],
  "invalid_key_lines":{"left":[],"right":[]},
  "differences":[{"key":["9007199254740993"],"left_rows":1,"right_rows":0,"presence":"missing"},
  {"key":["9007199254740994"],"left_rows":1,"right_rows":2}]}`
	op := contract.OperationIntent{RunID: "run", StepKey: "compare", AttemptID: "attempt", OperationID: "op",
		Payload: []byte(`{"left":{"id":"lhs","version":"1"},"right":{"id":"rhs","version":"2"},"mapping":{"keys":[{"left":"id","right":"id","type":"integer"}]}}`)}
	ref := executor.ProcessRef{RunID: op.RunID, AttemptID: op.AttemptID, OperationID: op.OperationID, Handle: "original"}
	for _, tc := range []struct {
		name, body    string
		wrongIdentity bool
	}{
		{name: "valid", body: body},
		{name: "inconsistent_counts", body: strings.Replace(body, `"missing_keys":1`, `"missing_keys":0`, 1)},
		{name: "omitted_zero_counter", body: strings.Replace(body, `"extra_keys":0,`, "", 1)},
		{name: "null_counter", body: strings.Replace(body, `"extra_keys":0`, `"extra_keys":null`, 1)},
		{name: "other_mapping", body: strings.Replace(body, `"type":"integer"`, `"type":"string"`, 1)},
		{name: "invalid_integer_key", body: strings.Replace(body, `"9007199254740993"`, `"001"`, 1)},
		{name: "truncated", body: body[:len(body)-1]},
		{name: "other_operation", body: body, wrongIdentity: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := &comparisonWorkspace{t: t, original: ref, body: tc.body}
			collector := ComparisonCollector{Executor: workspace, Artifacts: workspace}
			requested := ref
			if tc.wrongIdentity {
				requested.OperationID = "other"
			}
			record, counts, err := collector.Collect(t.Context(), op, requested)
			if tc.name != "valid" {
				if !errors.Is(err, ErrInvalidComparisonResult) || workspace.published.Identity.AttemptID != "" || (tc.wrongIdentity && workspace.reads != 0) {
					t.Fatalf("expected refusal before publication, reads=%d err=%v", workspace.reads, err)
				}
				return
			}
			if err != nil || counts.Missing != 1 || counts.RightDuplicates != 1 || record.Ref.ID != "diff" ||
				workspace.published.Identity != (artifact.PublicationIdentity{AttemptID: op.AttemptID, OutputSlot: "result"}) ||
				workspace.published.Kind != (contract.Ref{ID: "data-comparison-result", Version: "v1"}) {
				t.Fatalf("wrong original publication: record=%+v counts=%+v error=%v", record, counts, err)
			}
		})
	}
}
