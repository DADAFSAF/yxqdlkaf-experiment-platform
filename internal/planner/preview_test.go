package planner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	catalogfiles "github.com/DADAFSAF/yxqdlkaf-experiment-platform/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestResolveExplicitZeroFalseAndEmptyList(t *testing.T) {
	schema := map[string]contract.Parameter{
		"count":    {AllowOverride: true, Type: "integer", Default: 30},
		"enabled":  {Type: "boolean", Default: true},
		"tags":     {AllowOverride: true, Type: "array", Default: []string{"default"}},
		"optional": {Type: "string"},
	}
	saved := map[string]json.RawMessage{"count": json.RawMessage("8"), "enabled": json.RawMessage("false")}
	if _, err := ResolveParameters("step", schema, saved, map[string]json.RawMessage{"enabled": json.RawMessage("true")}, ParameterPolicy{}); err == nil {
		t.Fatal("undeclared override accepted")
	}
	overrides := map[string]json.RawMessage{"count": json.RawMessage("0"), "tags": json.RawMessage("[]")}
	values, err := ResolveParameters("step", schema, saved, overrides, ParameterPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 3 || string(values["count"].Value) != "0" || values["count"].Source != FromOverride ||
		string(values["enabled"].Value) != "false" || values["enabled"].Source != FromScenario ||
		string(values["tags"].Value) != "[]" || string(saved["count"]) != "8" {
		t.Fatalf("unexpected effective values: %+v", values)
	}
}

func TestPreviewServiceFreezesEffectiveParameterAndRejectsLimit(t *testing.T) {
	// This unit test needs only the recording contract, independent of other plugins.
	files := fstest.MapFS{}
	for _, path := range []string{"capabilities/http-record-v1.yaml", "providers/mitmdump-v1.yaml"} {
		data, err := catalogfiles.Declarations.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = &fstest.MapFile{Data: data}
	}
	directory, err := catalog.Load(files, catalog.Registry{
		Adapters:  []string{"http-traffic-record"},
		Providers: []string{"mitmdump"}, Executors: []string{"local-process"},
		DataTypes: []contract.Ref{{ID: "http-capture", Version: "v1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	capability := contract.Ref{ID: "traffic.http.record", Version: "v1"}
	savedBudget := int64(55_000)
	sc := scenario.Definition{
		BudgetMS: &savedBudget, ModelBudget: &scenario.ModelBudget{Limit: 2},
		Ref: contract.Ref{ID: "capture", Version: "v1"}, ProjectID: "local-project",
		Steps: []scenario.Step{{ID: "record", Capability: capability, Parameters: map[string]json.RawMessage{
			"durationSeconds": json.RawMessage("5"),
		}}},
	}
	limit := float64(15)
	store := &previewStore{save: true}
	resolverCalls := 0
	service := PreviewService{
		Scenarios: singleScene{sc}, Catalog: directory,
		Freezer: Freezer{Store: store, CurrentGeneration: func(context.Context) (string, error) { return "g1", nil }},
		Policies: map[contract.Ref]ParameterPolicy{capability: {
			HardBounds: map[string]ParameterBounds{"durationSeconds": {Maximum: &limit}},
		}},
		ResolveCandidate: func(_ context.Context, step scenario.Step, provider contract.Provider) (StepMaterial, error) {
			resolverCalls++
			if value := string(step.Parameters["durationSeconds"]); value != "12" {
				t.Fatalf("resolver saw %q, want preview override", value)
			}
			material := testExecution().Steps[0]
			material.Binding.Provider = provider.Metadata
			return StepMaterial{Target: material.Target, AdapterContract: material.AdapterContract,
				Binding: material.Binding, BudgetMS: material.BudgetMS, Intent: material.Intent}, nil
		},
		CheckExecution: func(_ context.Context, execution Execution) error {
			if len(execution.Steps) != 1 || string(execution.Steps[0].Parameters["durationSeconds"].Value) != "12" {
				t.Fatalf("whole-plan check received %+v", execution.Steps)
			}
			return nil
		},
	}
	request := PreviewRequest{Scenario: sc.Ref, Overrides: map[string]map[string]json.RawMessage{
		"record": {"durationSeconds": json.RawMessage("12.0")},
	}}
	result, err := service.Preview(t.Context(), request, 60_000, nil)
	if err != nil || result.ID == "" || result.PlanRef != store.snapshot.PlanRef ||
		result.Parameters["record"]["durationSeconds"].Source != FromOverride {
		t.Fatalf("preview failed: %+v, %v", result, err)
	}
	if store.snapshot.Execution.BudgetMS != savedBudget || result.BudgetMS != savedBudget || result.BudgetSource != FromScenario || result.ModelBudget == nil || result.ModelBudget.Limit != 2 {
		t.Fatalf("saved defaults not used: %+v", store.snapshot.Execution)
	}
	request.Overrides["record"]["durationSeconds"] = json.RawMessage("16")
	result, err = service.Preview(t.Context(), request, 60_000, nil)
	if err == nil || !strings.Contains(err.Error(), "deployment hard limits") || result.ID != "" || resolverCalls != 1 || store.writes != 1 {
		t.Fatalf("hard limit check did not block selection and persistence: %+v %v", result, err)
	}
	overrideBudget := int64(58_000)
	request.BudgetMS = &overrideBudget
	request.ModelBudget = &ModelBudget{Limit: 0}
	request.Overrides["record"]["durationSeconds"] = json.RawMessage("12")
	result, err = service.Preview(t.Context(), request, 60_000, nil)
	if err != nil || store.snapshot.Execution.BudgetMS != overrideBudget || result.BudgetMS != overrideBudget || result.BudgetSource != FromOverride || result.ModelBudget == nil || result.ModelBudget.Limit != 0 || sc.ModelBudget.Limit != 2 {
		t.Fatalf("one-run budget not applied independently: %+v %v", store.snapshot.Execution, err)
	}
	writes := store.writes
	tooLarge := int64(9223372036855)
	request.BudgetMS = &tooLarge
	if _, err := service.Preview(t.Context(), request, 60000, nil); err == nil || store.writes != writes {
		t.Fatal("unrepresentable Run budget was frozen")
	}
	if got := string(sc.Steps[0].Parameters["durationSeconds"]); got != "5" {
		t.Fatalf("saved scenario changed to %q", got)
	}
}

type singleScene struct{ scene scenario.Definition }

func (s singleScene) Find(_ context.Context, _ scenario.Ref) (scenario.Definition, error) {
	return s.scene, nil
}

func TestStepDurationBoundary(t *testing.T) {
	plan := testExecution()
	plan.Steps[0].BudgetMS = 9223372036854
	if err := validateExecution(plan); err != nil {
		t.Fatal(err)
	}
	plan.Steps[0].BudgetMS++
	if err := validateExecution(plan); err == nil {
		t.Fatal("unrepresentable step deadline accepted")
	}
}
