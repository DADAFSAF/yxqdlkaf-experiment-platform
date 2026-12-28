package bootstrap

import (
	"context"
	"errors"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type sampleLedger struct {
	ReplaySampleCatalog
	record    artifact.LifecycleRecord
	requested []contract.Ref
	err       error
}

func (l *sampleLedger) FindLifecycle(_ context.Context, ref contract.Ref) (artifact.LifecycleRecord, error) {
	l.requested = append(l.requested, ref)
	return l.record, l.err
}

func TestFrozenLoadInputRecheck(t *testing.T) {
	settings := loadFixture()
	settings.Load.Execution = &config.LoadExecutionSettings{}
	dir := alternateCatalog(t, "")
	sample := contract.Ref{ID: "input", Version: "v1"}
	selected := contract.Ref{ID: "other-k6", Version: "v1"}
	sc := scenario.Definition{Ref: contract.Ref{ID: "sample", Version: "v1"}, ProjectID: "shop", Steps: []scenario.Step{{
		ID: "load", Capability: capability.HTTPLoadRef, Provider: selected, Target: "api", Parameters: loadTestParameters(t),
		Inputs: map[string]scenario.Source{"sample": {Artifact: &sample}},
	}}}
	store := &extensionStore{}
	valid := artifact.LifecycleRecord{State: artifact.Available}
	valid.Ref = sample
	valid.ProjectID = "shop"
	valid.Kind = contract.Ref{ID: "load-dataset", Version: "v1"}
	valid.Body.SizeBytes = 1
	valid.Body.SHA256 = settings.Load.Targets[0].Sample.SHA256
	ledger := &sampleLedger{record: valid}
	preview, err := RecordingPreview(dir, extensionScene{sc}, planner.Freezer{Store: store, CurrentGeneration: func(context.Context) (string, error) { return "g1", nil }}, settings, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = preview.Preview(t.Context(), planner.PreviewRequest{Scenario: sc.Ref}, 120000, nil); err != nil {
		t.Fatal(err)
	}
	if len(ledger.requested) != 1 || ledger.requested[0] != sample || store.plan.Execution.Steps[0].Binding.Provider != selected {
		t.Fatal("unexpected preview lookup or provider substitution")
	}
	for _, tc := range []struct {
		name       string
		fail, want error
	}{
		{"valid", nil, nil}, {"wrong version", nil, runtime.ErrUnsupportedPlan}, {"other project", nil, runtime.ErrUnsupportedPlan}, {"changed bytes", nil, runtime.ErrUnsupportedPlan}, {"wrong kind", nil, runtime.ErrUnsupportedPlan}, {"oversize", nil, runtime.ErrUnsupportedPlan}, {"expired", nil, runtime.ErrUnsupportedPlan}, {"missing", artifact.ErrNotIndexed, runtime.ErrUnsupportedPlan}, {"timeout", context.DeadlineExceeded, context.DeadlineExceeded}, {"cancel", context.Canceled, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &sampleLedger{record: valid, err: tc.fail}
			switch tc.name {
			case "wrong version":
				l.record.Ref.Version = "v2"
			case "other project":
				l.record.ProjectID = "other"
			case "changed bytes":
				l.record.Body.SHA256 = "different"
			case "wrong kind":
				l.record.Kind.ID = "project-script"
			case "oversize":
				l.record.Body.SizeBytes = LoadSampleLimit + 1
			case "expired":
				l.record.ExpiredForNewUse = true
			}
			for _, previewOnly := range []bool{false, true} {
				lookup := &sampleLedger{record: l.record, err: l.err}
				deployment, err := validateRecordingDeployment(settings)
				if err != nil {
					t.Fatal(err)
				}
				deployment.samples = lookup
				deployment.load.previewOnly = previewOnly
				err = deployment.checkExecution(t.Context(), store.plan.Execution)
				var bad *planner.RelationshipError
				switch {
				case tc.want == nil || previewOnly && errors.Is(tc.fail, artifact.ErrNotIndexed):
					if err != nil {
						t.Fatal(err)
					}
				case tc.want == runtime.ErrUnsupportedPlan:
					if !errors.As(err, &bad) || bad.Step != "load" || bad.Field != "inputs.sample" {
						t.Fatalf("expected sample error, got %v", err)
					}
				default:
					if !errors.Is(err, tc.want) {
						t.Fatalf("expected %v, got %v", tc.want, err)
					}
				}
			}
			err := ValidateTrafficPlan(t.Context(), dir, settings, l, store.plan)
			if !errors.Is(err, tc.want) || len(l.requested) != 1 || l.requested[0] != sample {
				t.Fatalf("got %v, requests %v", err, l.requested)
			}
		})
	}
}
