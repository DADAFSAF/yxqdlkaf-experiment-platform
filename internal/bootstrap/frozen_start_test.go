package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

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
	settings := config.PreviewSettings{RecordingMaxBytes: 5000, Location: reg, RecordingToolSHA256: strings.Repeat("a", 64), Targets: []config.HTTPTarget{{Registration: reg, ProjectID: "shop", URL: "https://fixture.invalid"}}}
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
	if err := guard(t.Context(), intent, (contract.StartCall{Intent: intent}).ExecutionCall()); err != nil || calls != 1 {
		t.Fatal("original binding did not reach ledger", err)
	}
	disabled := StartGuard(recordingCatalog(t, "", "", "disabled"), ledger)
	if err := disabled(t.Context(), intent, (contract.StartCall{Intent: intent}).ExecutionCall()); !errors.Is(err, runtime.ErrUnsupportedPlan) || calls != 1 {
		t.Fatal("disabled provider reached ledger", err)
	}
	intent.BindingDigest = "other"
	if err := guard(t.Context(), intent, contract.ExecutionCall{}); !errors.Is(err, runtime.ErrUnsupportedPlan) || calls != 1 {
		t.Fatal("mismatched digest reached ledger", err)
	}
	frozen := planner.ExecutionStep{ID: step.ID, Capability: step.Capability, Target: m.Target, AdapterContract: m.AdapterContract, Binding: m.Binding, BudgetMS: m.BudgetMS, Intent: m.Intent, Outputs: m.Outputs, Limits: m.Limits, Parameters: map[string]planner.FrozenParameter{"durationSeconds": {Value: step.Parameters["durationSeconds"], Unit: "s"}}}
	plan := planner.Snapshot{Execution: planner.Execution{ProjectID: "shop", BudgetMS: 60000, Steps: []planner.ExecutionStep{frozen}}}

	t.Run("original recording limits and target", func(t *testing.T) {
		adapter, _ := d.adapterFor(step.Capability)
		again, err := d.resolve(t.Context(), step, decl)
		if err != nil || !bytes.Equal(again.Intent, m.Intent) {
			t.Fatal("non-deterministic material", err)
		}
		for _, mutation := range []struct{ from, to string }{
			{"fixture.invalid", "other.invalid"}, {":5000", ":5001"}, {":5000", ":4999"}, {":30", ":31"},
		} {
			drift := again
			drift.Intent = bytes.Replace(again.Intent, []byte(mutation.from), []byte(mutation.to), 1)
			if bytes.Equal(drift.Intent, m.Intent) || adapter.matchesTrafficBinding(frozen, drift) {
				t.Errorf("accepted adapter drift %s", mutation.to)
			}
		}
		drift := again
		drift.Limits = map[string]int64{"max_bytes": 5001}
		if adapter.matchesTrafficBinding(frozen, drift) {
			t.Fatal("accepted different limit metadata")
		}
		changed := settings
		changed.RecordingToolSHA256 = strings.Repeat("b", 64)
		if err := ValidateTrafficPlan(t.Context(), original, changed, nil, plan); !errors.Is(err, runtime.ErrUnsupportedPlan) {
			t.Fatal("accepted executable change on same contract", err)
		}
		changed = settings
		changed.RecordingMaxBytes = 6000
		if err := ValidateTrafficPlan(t.Context(), original, changed, nil, plan); err != nil {
			t.Fatal("looser ceiling must preserve frozen limit", err)
		}
		changed.RecordingMaxBytes = 4999
		if err := ValidateTrafficPlan(t.Context(), original, changed, nil, plan); !errors.Is(err, runtime.ErrUnsupportedPlan) {
			t.Fatal("accepted lower ceiling", err)
		}
		if !bytes.Equal(frozen.Intent, again.Intent) || frozen.Limits["max_bytes"] != 5000 {
			t.Fatal("mutated frozen plan")
		}
	})
	t.Run("cancelled or expired", func(t *testing.T) {
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer stop()
		for _, ctx := range []context.Context{cancelled, expired} {
			if err := ValidateTrafficPlan(ctx, original, settings, nil, plan); !errors.Is(err, ctx.Err()) {
				t.Errorf("want %v, got %v", ctx.Err(), err)
			}
		}
	})
	t.Run("new required default applies to future previews only", func(t *testing.T) {
		dir := recordingCatalog(t, "  parameters:", "  parameters:\n    clientHint: {type: integer, required: true, default: 0}", "")
		capability, ok := dir.Capability(step.Capability)
		if !ok {
			t.Fatal("updated capability missing")
		}
		values, err := planner.ResolveParameters(step.ID, capability.Spec.Parameters, step.Parameters, nil, planner.ParameterPolicy{})
		if err != nil || values["clientHint"].Source != planner.FromDefault || string(values["clientHint"].Value) != "0" {
			t.Fatalf("new preview lost default: %v, %v", values, err)
		}
		before, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateTrafficPlan(t.Context(), dir, settings, nil, plan); err != nil {
			t.Fatal(err)
		}
		after, err := json.Marshal(plan)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("recheck changed frozen plan: %v", err)
		}
	})
	for _, tc := range []struct{ name, change, replacement, disabled, field string }{
		{"unchanged", "", "", "", ""},
		{"required without default", "  parameters:", "  parameters:\n    clientHint: {type: integer, required: true}", "", "parameters.clientHint"},
		{"optional added", "  parameters:", "  parameters:\n    clientHint: {type: string}", "", ""},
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
