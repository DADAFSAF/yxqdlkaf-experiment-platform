package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func recordingCatalog(t *testing.T, change, replacement, disabled string) *catalog.Catalog {
	t.Helper()
	files := fstest.MapFS{}
	for _, path := range []string{"capabilities/http-record-v1.yaml", "providers/mitmdump-v1.yaml"} {
		data, err := os.ReadFile("../../catalog/" + path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(path, "providers/") {
			if disabled != "" {
				data = append(data, []byte("\n  startupDisabledReason: "+disabled+"\n")...)
			}
		} else if change != "" {
			if !strings.Contains(string(data), change) {
				t.Fatalf("fixture missing %s", change)
			}
			data = []byte(strings.Replace(string(data), change, replacement, 1))
		}
		files[path] = &fstest.MapFile{Data: data}
	}
	dir, err := catalog.Load(files, catalog.Registry{Adapters: []string{"http-traffic-record"}, Providers: []string{"mitmdump"}, Executors: []string{"local-process"}, DataTypes: []contract.Ref{{ID: "http-capture", Version: "v1"}}})
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestFrozenStartRecheck(t *testing.T) {
	reg := config.Registration{ID: "fixture", Authority: "fixture", Revision: "1"}
	settings := config.PreviewSettings{Location: reg, RecordingToolSHA256: strings.Repeat("a", 64), Targets: []config.HTTPTarget{{Registration: reg, ProjectID: "shop", URL: "https://fixture.invalid"}}}
	d, err := validateRecordingDeployment(settings)
	if err != nil {
		t.Fatal(err)
	}
	original := recordingCatalog(t, "", "", "")
	decl, _ := original.Provider(contract.Ref{ID: "mitmdump", Version: "v1"})
	step := scenario.Step{ID: "record", Capability: contract.Ref{ID: "traffic.http.record", Version: "v1"}, Target: "fixture", Parameters: map[string]json.RawMessage{"durationSeconds": json.RawMessage("30")}}
	m, err := d.resolve(t.Context(), step, decl)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(m.Binding)
	if err != nil {
		t.Fatal(err)
	}
	intent := contract.OperationIntent{Action: contract.ActionStart, Provider: m.Binding.ProviderImplementation, Executor: m.Binding.ExecutorImplementation, BindingDigest: m.Binding.ContractDigest, Binding: raw}
	calls := 0
	ledger := func(context.Context, contract.OperationIntent, contract.ExecutionCall) error { calls++; return nil }
	guard := StartGuard(original, ledger)
	if err := guard(t.Context(), intent, contract.ExecutionCall{}); err != nil || calls != 1 {
		t.Fatal("original binding did not reach ledger", err)
	}
	disabled := StartGuard(recordingCatalog(t, "", "", "disabled"), ledger)
	if err := disabled(t.Context(), intent, contract.ExecutionCall{}); !errors.Is(err, runtime.ErrUnsupportedPlan) || calls != 1 {
		t.Fatal("disabled provider reached ledger", err)
	}
	intent.BindingDigest = "other"
	if err := guard(t.Context(), intent, contract.ExecutionCall{}); !errors.Is(err, runtime.ErrUnsupportedPlan) || calls != 1 {
		t.Fatal("mismatched digest reached ledger", err)
	}
	frozen := planner.ExecutionStep{ID: step.ID, Capability: step.Capability, Target: m.Target, AdapterContract: m.AdapterContract, Binding: m.Binding, BudgetMS: m.BudgetMS, Intent: m.Intent, Outputs: m.Outputs, Limits: m.Limits, Parameters: map[string]planner.FrozenParameter{"durationSeconds": {Value: step.Parameters["durationSeconds"], Unit: "s"}}}
	plan := planner.Snapshot{Execution: planner.Execution{ProjectID: "shop", BudgetMS: 60000, Steps: []planner.ExecutionStep{frozen}}}
	for _, tc := range []struct{ name, change, replacement, disabled, field string }{
		{"unchanged", "", "", "", ""},
		{"default only", "default: 300", "default: 15", "", ""},
		{"disabled", "", "", "control only", "provider"},
		{"lowered maximum", "maximum: 300, default: 300", "maximum: 20, default: 15", "", "parameters.durationSeconds"},
		{"different unit", "unit: s", "unit: ms", "", "parameters.durationSeconds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := recordingCatalog(t, tc.change, tc.replacement, tc.disabled)
			err := ValidateTrafficPlan(t.Context(), dir, settings, nil, plan)
			if tc.field == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var diagnostic *planner.RelationshipError
			if !errors.Is(err, runtime.ErrUnsupportedPlan) || !errors.As(err, &diagnostic) || diagnostic.Step != step.ID || diagnostic.Field != tc.field {
				t.Fatalf("want rejected %s, got %v", tc.field, err)
			}
		})
	}
}
