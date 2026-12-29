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

type generatorWorkspace struct {
	manifest  string
	reads     int
	published artifact.PublicationSpec
}

func (w *generatorWorkspace) OpenOutput(_ context.Context, _ executor.ProcessRef, file string) (io.ReadCloser, error) {
	w.reads++
	switch file {
	case generatorManifest:
		return io.NopCloser(strings.NewReader(w.manifest)), nil
	case generatedDataset:
		return io.NopCloser(strings.NewReader(`{"id":"a"}`)), nil
	}
	return nil, errors.New("unexpected output")
}

func (w *generatorWorkspace) Publish(_ context.Context, spec artifact.PublicationSpec, _ io.Reader, _ int64) (artifact.Record, error) {
	w.published = spec
	return artifact.Record{}, nil
}

func TestGeneratorManifestCount(t *testing.T) {
	op := contract.OperationIntent{RunID: "run", AttemptID: "attempt", OperationID: "op", Payload: []byte(`{"rows":2,"key_field":"id"}`)}
	ref := executor.ProcessRef{RunID: op.RunID, AttemptID: op.AttemptID, OperationID: op.OperationID, Handle: "original"}
	for _, tc := range []struct {
		name, manifest string
		valid          bool
	}{
		{"explicit zero", `{"reported_rows":0,"note":"partial"}`, true},
		{"duplicate", `{"reported_rows":2,"reported_rows":1}`, false},
		{"escaped duplicate", `{"reported_rows":1,"reported_\u0072ows":1}`, false},
		{"missing", `{}`, false},
		{"null", `{"reported_rows":null}`, false},
		{"wrong case", `{"REPORTED_ROWS":1}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &generatorWorkspace{manifest: tc.manifest}
			collector := GeneratorCollector{Executor: w, Artifacts: w}
			_, counts, err := collector.Collect(t.Context(), op, ref)
			if tc.valid {
				if err != nil || counts.Requested != 2 || counts.Reported != 0 || counts.Verified != 1 ||
					w.published.ReportedRows == nil || *w.published.ReportedRows != 0 {
					t.Fatalf("lost original counts: %+v, err=%v", counts, err)
				}
			} else if !errors.Is(err, ErrInvalidGeneratedDataset) || w.reads != 1 || w.published.Identity.AttemptID != "" {
				t.Fatalf("invalid manifest reached dataset: reads=%d published=%+v err=%v", w.reads, w.published.Identity, err)
			}
		})
	}
}
