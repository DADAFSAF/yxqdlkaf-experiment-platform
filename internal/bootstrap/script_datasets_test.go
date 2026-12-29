package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestConvertedDatasetComparison(t *testing.T) {
	source := planner.ExecutionStep{ID: "source", Capability: capability.GeneratorRef}
	convert := planner.ExecutionStep{ID: "convert", Capability: capability.GeneratorRef, Inputs: map[string]scenario.Source{"dataset": {Step: "source", Output: "dataset"}}}
	file := contract.Ref{ID: "baseline", Version: "3"}
	diff := planner.ExecutionStep{ID: "diff", Capability: capability.ComparisonRef, Inputs: map[string]scenario.Source{
		"left": {Step: "convert", Output: "dataset"}, "right": {Artifact: &file}}}
	batch := planner.Execution{Steps: []planner.ExecutionStep{diff, source, convert}}
	if err := checkSampleChain(nil, batch); err != nil {
		t.Fatal(err)
	}
	diff.Inputs["left"] = scenario.Source{Artifact: &file}
	if err := checkSampleChain(nil, batch); err == nil {
		t.Fatal("detached comparison accepted")
	}
}

func TestScriptDatasetFreezeAndAdmission(t *testing.T) {
	dir, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	settings := loadFixture()
	settings.Load.Execution = &config.LoadExecutionSettings{}
	settings.Comparison = &config.ComparisonSettings{ToolSHA256: strings.Repeat("1", 64), Execution: &config.ComparisonExecutionSettings{},
		Targets: []config.ComparisonTarget{{Registration: config.Registration{ID: "workspace", Revision: "v1", Authority: "fixture"}, ProjectID: "shop", GeneratorSHA256: strings.Repeat("2", 64)}}}
	var valid artifact.LifecycleRecord
	valid.State = artifact.Available
	valid.ProjectID = "shop"
	valid.Kind = contract.Ref{ID: "load-dataset", Version: "v1"}
	valid.Ref = contract.Ref{ID: "input", Version: "v1"}
	valid.Body.SizeBytes = 4
	valid.Body.SHA256 = settings.Load.Targets[0].Sample.SHA256
	ledger := &sampleLedger{record: valid}
	generator := scenario.Step{ID: "source", Target: "workspace", Capability: capability.GeneratorRef, Parameters: map[string]json.RawMessage{"rows": []byte("10"), "keyField": []byte(`"id"`)}}
	convert := generator
	convert.ID = "convert"
	convert.Inputs = map[string]scenario.Source{"dataset": {Step: "source", Output: "dataset"}}
	load := scenario.Step{ID: "load", Target: "api", Capability: capability.HTTPLoadRef, Parameters: loadTestParameters(t),
		Inputs: map[string]scenario.Source{"sample": {Artifact: &valid.Ref}, "dataset": {Step: "convert", Output: "dataset"}}}
	check := func(steps []scenario.Step, want string) {
		t.Helper()
		scene := scenario.Definition{Ref: contract.Ref{ID: "chain", Version: "v1"}, ProjectID: "shop", Steps: steps}
		store := &extensionStore{}
		service, err := RecordingPreview(dir, extensionScene{scene}, planner.Freezer{Store: store, CurrentGeneration: func(context.Context) (string, error) { return "g1", nil }}, settings, ledger)
		if err != nil {
			t.Fatal(err)
		}
		_, err = service.Preview(t.Context(), planner.PreviewRequest{Scenario: scene.Ref}, 900000, nil)
		if want == "" {
			if err == nil || store.plan.ID != "" {
				t.Fatalf("invalid input frozen: %v", err)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := store.plan.Execution.EvaluationRule; got != want {
			t.Fatalf("rule %s want %s", got, want)
		}
		if err = ValidateTrafficPlan(t.Context(), dir, settings, ledger, store.plan); err != nil {
			t.Fatal(err)
		}
		for _, s := range store.plan.Execution.Steps {
			var payload struct {
				Producer string `json:"dataset_step"`
			}
			if err = json.Unmarshal(s.Intent, &payload); err != nil || payload.Producer != s.Inputs["dataset"].Step {
				t.Fatalf("lost source: %s %v", s.ID, err)
			}
		}
		if want == evaluation.LoadRule {
			loadInputs := store.plan.Execution.Steps[0].Inputs
			original := loadInputs["dataset"]
			replacement := "source"
			if original.Step == "source" {
				replacement = "convert"
			}
			loadInputs["dataset"] = scenario.Source{Step: replacement, Output: "dataset"}
			if err = ValidateTrafficPlan(t.Context(), dir, settings, ledger, store.plan); !errors.Is(err, runtime.ErrUnsupportedPlan) {
				t.Fatalf("rewired plan: %v", err)
			}
			loadInputs["dataset"] = original
		}
	}
	check([]scenario.Step{load, convert, generator}, evaluation.LoadRule)
	other := convert
	other.ID = "second"
	check([]scenario.Step{generator, convert, other}, evaluation.GenerationRule)
	load.Inputs["dataset"] = scenario.Source{Step: "source", Output: "dataset"}
	check([]scenario.Step{load, convert, generator}, evaluation.LoadRule)
	extra := load
	extra.ID = "other-load"
	check([]scenario.Step{load, extra, generator}, "")
	load.Inputs["dataset"] = scenario.Source{Step: "source", Output: "dataset", Coverage: &contract.DatasetRequirement{MinRows: 11}}
	load.Dependencies = []scenario.Dependency{{Step: "source", Gate: scenario.AfterTerminal}}
	check([]scenario.Step{load, generator}, "")
	load.Inputs["dataset"] = scenario.Source{Artifact: &valid.Ref}
	check([]scenario.Step{load, generator}, "")
	load.Inputs["dataset"] = scenario.Source{Step: "source", Output: "dataset"}
	delete(load.Inputs, "sample")
	check([]scenario.Step{load, generator}, "")
	convert.Inputs["dataset"] = scenario.Source{Step: "convert", Output: "dataset"}
	check([]scenario.Step{convert}, "")
}
