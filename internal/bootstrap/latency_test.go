package bootstrap

import (
	"encoding/json"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestLatencyRouteRegistration(t *testing.T) {
	s := loadFixture()
	source := s.Load.Targets[0]
	reg := func(id string) config.Registration {
		return config.Registration{Authority: "infra", ID: id, Revision: "r1"}
	}
	route := config.LatencyTarget{Registration: reg("route"), ProjectID: source.ProjectID, LoadTarget: source.Registration,
		Instance: reg("proxy"), ProxyName: "private", ResetScope: source.ResetScope, ObservationSource: reg("caller"),
		Direction: "downstream", ToolVersion: "v2", MaxLatencyMS: 250, MaxDurationSeconds: 10, ControlBudgetMS: 1000}
	for name, change := range map[string]func(*config.LatencyTarget){
		"instance":           func(r *config.LatencyTarget) { r.Instance.Revision = "" },
		"direction":          func(r *config.LatencyTarget) { r.Direction = "upstream" },
		"proxy path":         func(r *config.LatencyTarget) { r.ProxyName = "../other" },
		"project":            func(r *config.LatencyTarget) { r.ProjectID = "other" },
		"source revision":    func(r *config.LatencyTarget) { r.LoadTarget.Revision = "other" },
		"reset scope":        func(r *config.LatencyTarget) { r.ResetScope.ID = "other" },
		"reset revision":     func(r *config.LatencyTarget) { r.ResetScope.Revision = "other" },
		"observation":        func(r *config.LatencyTarget) { r.ObservationSource.Authority = "other" },
		"control budget":     func(r *config.LatencyTarget) { r.ControlBudgetMS = 0 },
		"unbounded delay":    func(r *config.LatencyTarget) { r.MaxLatencyMS = 0 },
		"unbounded duration": func(r *config.LatencyTarget) { r.MaxDurationSeconds = 0 },
	} {
		invalid := route
		change(&invalid)
		s.LatencyTargets = []config.LatencyTarget{invalid}
		if _, err := validateRecordingDeployment(s); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	s.LatencyTargets = []config.LatencyTarget{route, route}
	if _, err := validateRecordingDeployment(s); err == nil {
		t.Fatal("duplicate route")
	}
	dir, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := dir.Provider(contract.Ref{ID: capability.ToxiproxyImplementation, Version: "v1"})
	if !ok {
		t.Fatal("missing provider")
	}
	step := scenario.Step{ID: "delay", Target: "route", Capability: capability.NetworkLatencyRef,
		Parameters:   map[string]json.RawMessage{"latencyMs": []byte("50"), "durationSeconds": []byte("4"), "recoveryMs": []byte("2000")},
		Dependencies: []scenario.Dependency{{Step: "load", Gate: scenario.WhileRunning}}}
	freeze := func(r config.LatencyTarget) string {
		t.Helper()
		s.LatencyTargets = []config.LatencyTarget{r}
		deployment, err := validateRecordingDeployment(s)
		if err != nil {
			t.Fatal(err)
		}
		material, err := deployment.resolve(t.Context(), step, p)
		if err != nil {
			t.Fatal(err)
		}
		frozen := planner.ExecutionStep{AdapterContract: material.AdapterContract, Binding: material.Binding,
			Target: material.Target, Intent: material.Intent, Limits: material.Limits, Cleanup: material.Cleanup, BudgetMS: material.BudgetMS}
		adapter := previewAdapters[step.Capability]
		if !adapter.matchesTrafficBinding(frozen, material) {
			t.Fatal("rejected original route")
		}
		for _, cleanup := range []json.RawMessage{nil, []byte(`{"proxy_name":"different"}`)} {
			frozen.Cleanup = cleanup
			if adapter.matchesTrafficBinding(frozen, material) {
				t.Fatal("accepted missing or changed removal route")
			}
		}
		return material.Binding.ContractDigest
	}
	original := freeze(route)
	for name, change := range map[string]func(*config.LatencyTarget){
		"instance":       func(r *config.LatencyTarget) { r.Instance.Revision = "next" },
		"proxy":          func(r *config.LatencyTarget) { r.ProxyName = "other" },
		"observation":    func(r *config.LatencyTarget) { r.ObservationSource.Revision = "next" },
		"control budget": func(r *config.LatencyTarget) { r.ControlBudgetMS++ },
		"version":        func(r *config.LatencyTarget) { r.ToolVersion = "v3" },
	} {
		next := route
		change(&next)
		if freeze(next) == original {
			t.Errorf("%s drift undetected", name)
		}
	}
}
