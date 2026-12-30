package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type copyFiles struct {
	sampleLedger
	reads []string
	err   error
}

func (f *copyFiles) ProjectFile(_ context.Context, project string, ref, kind contract.Ref, suffix string) ([]byte, error) {
	f.reads = append(f.reads, project)
	if f.err != nil || ref.ID != project || kind != capability.ProjectScriptRef {
		return nil, f.err
	}
	return []byte("approved"), nil
}

func TestPreviewFileScope(t *testing.T) {
	d := recordingDeployment{files: make(map[previewFileKey][]byte)}
	f := &copyFiles{}
	read := func(ctx context.Context, project, version string) error {
		_, err := d.readProjectFile(ctx, f, project, contract.Ref{ID: "shop", Version: version}, capability.ProjectScriptRef, ".js")
		return err
	}
	f.err = errors.New("temporary")
	if read(t.Context(), "shop", "1") == nil {
		t.Fatal("lost failure")
	}
	f.err = nil
	for _, v := range []string{"1", "1", "2"} {
		if err := read(t.Context(), "shop", v); err != nil {
			t.Fatal(err)
		}
	}
	if err := read(t.Context(), "other", "1"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(read(ctx, "shop", "1"), context.Canceled) || len(f.reads) != 4 {
		t.Fatal(f.reads)
	}
}

func TestCopyChecksTargetBeforeOpeningFiles(t *testing.T) {
	dir, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	settings := loadFixture()
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("approved")))
	settings.Load.Execution = &config.LoadExecutionSettings{}
	settings.Load.Targets[0].Script.SHA256 = digest
	settings.Comparison = &config.ComparisonSettings{ToolSHA256: digest, Execution: &config.ComparisonExecutionSettings{},
		Targets: []config.ComparisonTarget{{Registration: config.Registration{ID: "workspace", Revision: "v1", Authority: "fixture"}, ProjectID: "shop", GeneratorSHA256: digest}}}
	sample := contract.Ref{ID: "input", Version: "v1"}
	for _, step := range []scenario.Step{
		{ID: "load", Target: "api", Capability: capability.HTTPLoadRef, Parameters: loadTestParameters(t),
			Inputs: map[string]scenario.Source{"sample": {Artifact: &sample}}},
		{ID: "generate", Target: "workspace", Capability: capability.GeneratorRef,
			Parameters: map[string]json.RawMessage{"rows": []byte("10"), "keyField": []byte(`"id"`)}, Inputs: map[string]scenario.Source{}},
	} {
		t.Run(step.ID, func(t *testing.T) {
			files := &copyFiles{}
			files.record.Ref, files.record.ProjectID, files.record.State = sample, "shop", artifact.Available
			files.record.Kind = contract.Ref{ID: "load-dataset", Version: "v1"}
			files.record.Body.SizeBytes, files.record.Body.SHA256 = 4, settings.Load.Targets[0].Sample.SHA256
			store := &extensionStore{}
			freeze := func(project, script string) error {
				t.Helper()
				files.reads = nil
				step.Inputs["script"] = scenario.Source{Artifact: &contract.Ref{ID: script, Version: "1"}}
				scene := scenario.Definition{Ref: contract.Ref{ID: "copy", Version: "v1"}, ProjectID: project, Steps: []scenario.Step{step}}
				service, err := RecordingPreview(dir, extensionScene{scene}, planner.Freezer{Store: store, CurrentGeneration: func(context.Context) (string, error) { return "g1", nil }}, settings, files)
				if err != nil {
					t.Fatal(err)
				}
				_, err = service.Preview(t.Context(), planner.PreviewRequest{Scenario: scene.Ref}, 120000, nil)
				return err
			}
			var bad *planner.RelationshipError
			if err := freeze("other", "shop"); !errors.As(err, &bad) || bad.Field != "target" || len(files.reads) != 0 || len(files.requested) != 0 {
				t.Errorf("foreign target: %v, project reads=%v sample reads=%v", err, files.reads, files.requested)
			}
			if err := freeze("shop", "other"); !errors.As(err, &bad) || bad.Field != "inputs.script" || bad.Step != step.ID {
				t.Errorf("foreign script: %v", err)
			}
			step.Inputs["template"] = scenario.Source{Artifact: &contract.Ref{ID: "other", Version: "1"}}
			if err := freeze("shop", "shop"); !errors.As(err, &bad) || bad.Field != "inputs.template" || bad.Step != step.ID {
				t.Errorf("foreign template: %v", err)
			}
			delete(step.Inputs, "template")
			if err := freeze("shop", "shop"); err != nil || len(files.reads) != 1 || files.reads[0] != "shop" {
				t.Fatalf("rebound: %v, reads=%v", err, files.reads)
			}
			for _, cause := range []error{context.Canceled, context.DeadlineExceeded, nil} {
				files.err = cause
				err := ValidateTrafficPlan(t.Context(), dir, settings, files, store.plan)
				if !errors.Is(err, cause) {
					t.Errorf("admission: %v, want %v", err, cause)
				}
			}
			files.reads = nil
			foreign := store.plan
			foreign.Execution.ProjectID = "other"
			if err := ValidateTrafficPlan(t.Context(), dir, settings, files, foreign); !errors.Is(err, runtime.ErrUnsupportedPlan) || len(files.reads) != 0 {
				t.Errorf("foreign admission: %v, reads=%v", err, files.reads)
			}
		})
	}
}
