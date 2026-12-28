package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func loadFixture() config.PreviewSettings {
	reg := func(id string) config.Registration {
		return config.Registration{Authority: "infra", ID: id, Revision: "r1"}
	}
	return config.PreviewSettings{Location: reg("generator"), Load: &config.LoadSettings{
		ToolVersion: "v1.0.0", ToolSHA256: strings.Repeat("a", 64),
		Targets: []config.LoadTarget{{
			Registration: reg("api"), ProjectID: "shop", Machine: reg("worker"), ResetScope: reg("scope"), ObservationSource: reg("meter"),
			URL: "https://fixture.invalid/service", Method: "POST",
			Script:                 config.LoadAsset{ID: "workload", Version: "v1", SHA256: strings.Repeat("b", 64)},
			Sample:                 config.LoadAsset{ID: "input", Version: "v1", SHA256: strings.Repeat("c", 64)},
			MaxIterationsPerSecond: 10, MaxDurationSeconds: 60, MaxVUs: 8,
		}},
	}}
}

func TestLoadBindingRegistration(t *testing.T) {
	for name, edit := range map[string]func(*config.PreviewSettings){
		"missing generator": func(s *config.PreviewSettings) { s.Location.ID = "" },
		"wrong authority":   func(s *config.PreviewSettings) { s.Load.Targets[0].Machine.Authority = "other" },
		"missing reset":     func(s *config.PreviewSettings) { s.Load.Targets[0].ResetScope.Revision = "" },
		"missing source":    func(s *config.PreviewSettings) { s.Load.Targets[0].ObservationSource.ID = "" },
		"duplicate":         func(s *config.PreviewSettings) { s.Load.Targets = append(s.Load.Targets, s.Load.Targets[0]) },
		"unversioned":       func(s *config.PreviewSettings) { s.Load.ToolVersion = " " },
		"tool digest":       func(s *config.PreviewSettings) { s.Load.ToolSHA256 = "broken" },
		"script digest":     func(s *config.PreviewSettings) { s.Load.Targets[0].Script.SHA256 = strings.Repeat("A", 64) },
		"sample digest":     func(s *config.PreviewSettings) { s.Load.Targets[0].Sample.SHA256 = "" },
		"rate limit":        func(s *config.PreviewSettings) { s.Load.Targets[0].MaxIterationsPerSecond = 0 },
		"method":            func(s *config.PreviewSettings) { s.Load.Targets[0].Method = "" },
		"credentials":       func(s *config.PreviewSettings) { s.Load.Targets[0].URL = "https://user@fixture.invalid/path" },
		"query":             func(s *config.PreviewSettings) { s.Load.Targets[0].URL += "?private=value" },
	} {
		t.Run(name, func(t *testing.T) {
			s := loadFixture()
			edit(&s)
			if _, err := validateRecordingDeployment(s); err == nil {
				t.Fatal("invalid load deployment accepted")
			}
		})
	}
}

func TestLoadCatalogAndFreeze(t *testing.T) {
	directory, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	selected := directory.Search(catalog.Query{Category: "load", Tags: []string{"http"}})
	if len(selected) != 1 || selected[0].Metadata.ID != capability.HTTPLoadRef.ID {
		t.Fatal("missing load category or http tag")
	}
	decl := selected[0].Spec
	provider, ok := directory.Provider(*decl.DefaultProvider)
	if !ok {
		t.Fatal("missing load provider")
	}
	p := loadTestParameters(t)
	if _, err := planner.ResolveParameters("test", decl.Parameters, p, nil, planner.ParameterPolicy{}); err != nil {
		t.Fatal(err)
	}
	for name, spec := range decl.Parameters {
		if !spec.Required || spec.Default != nil {
			t.Errorf("unexpected implicit control %q", name)
		}
	}
	step := scenario.Step{ID: "test", Capability: capability.HTTPLoadRef, Target: "api", Parameters: p,
		Inputs: map[string]scenario.Source{"sample": {Artifact: &contract.Ref{ID: "input", Version: "v1"}}}}
	var absent *loadDeployment
	if _, err := absent.resolve(step, provider); err == nil {
		t.Fatal("load resolved without deployment")
	}
	freeze := func(s config.PreviewSettings) string {
		t.Helper()
		d, err := validateRecordingDeployment(s)
		if err != nil {
			t.Fatal(err)
		}
		m, err := d.resolve(t.Context(), step, provider)
		if err != nil {
			t.Fatal(err)
		}
		e := planner.Execution{Steps: []planner.ExecutionStep{{Resources: m.Resources, Binding: m.Binding, Target: m.Target, Intent: m.Intent}}}
		digest, err := planner.ExecutionDigest(e)
		if err != nil {
			t.Fatal(err)
		}
		return digest
	}
	original := freeze(loadFixture())
	s := loadFixture()
	w := &contract.WorkloadTarget{Mode: "docker", Socket: "/run/engine.sock", Image: "tool@sha256:" + strings.Repeat("a", 64)}
	s.Load.Execution = &config.LoadExecutionSettings{Workload: w}
	docker := freeze(s)
	w.Mode, w.Namespace, w.Node = "k8s", "test", "worker"
	job := freeze(s)
	w.Node = "other"
	if docker == original || job == original || job == docker || freeze(s) == job {
		t.Fatal("changed workload retained original plan")
	}
	w.Image = "tool:latest"
	if _, err := validateRecordingDeployment(s); err == nil {
		t.Fatal("accepted unpinned image")
	}
	for name, edit := range map[string]func(*config.LoadTarget){
		"source":   func(t *config.LoadTarget) { t.ObservationSource.Revision = "r2" },
		"script":   func(t *config.LoadTarget) { t.Script.Version = "v2" },
		"sample":   func(t *config.LoadTarget) { t.Sample.SHA256 = strings.Repeat("d", 64) },
		"endpoint": func(t *config.LoadTarget) { t.URL += "/other" },
	} {
		s := loadFixture()
		edit(&s.Load.Targets[0])
		if freeze(s) == original {
			t.Errorf("%s did not affect the plan digest", name)
		}
	}
}

func TestResetApprovalBoundary(t *testing.T) {
	cfg := loadFixture()
	target := cfg.Load.Targets[0]
	reg := func(id string) config.Registration {
		return config.Registration{ID: id, Revision: "r1", Authority: "infra"}
	}
	ref := func(id string) contract.Ref { return contract.Ref{ID: id, Version: "r1"} }
	target.ResetApproval = &config.ResetApproval{Registration: reg("grant"), Volume: "ubuntu_root", BindingSHA256: strings.Repeat("d", 64),
		ExclusiveLease: reg("exclusive"), StorageClearance: reg("outside"), Baseline: reg("baseline"), ResetBudgetMS: 30000, CheckBudgetMS: 5000}
	request := scenario.ResetRequest{Step: "load", Target: ref("api"), Machine: ref("worker"), Scope: ref("scope"), Approval: ref("grant")}
	e := planner.Execution{ProjectID: "shop", Steps: []planner.ExecutionStep{{ID: "load", Capability: capability.HTTPLoadRef, Target: targetIdentity(target.Registration)}}}
	resolve := func(candidate config.LoadTarget) error {
		cfg.Load.Targets[0] = candidate
		load, err := configuredLoad(cfg.Location, cfg.Load)
		if err != nil {
			return err
		}
		_, err = (recordingDeployment{load: load}).resolveReset(e, request)
		return err
	}
	if err := resolve(target); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*config.LoadTarget){
		"project":   func(x *config.LoadTarget) { x.ProjectID = "other" },
		"missing":   func(x *config.LoadTarget) { x.ResetApproval = nil },
		"authority": func(x *config.LoadTarget) { x.ResetApproval.Authority = "scenario" },
		"storage":   func(x *config.LoadTarget) { x.ResetApproval.StorageClearance.Revision = "" },
		"binding":   func(x *config.LoadTarget) { x.ResetApproval.BindingSHA256 = "broken" },
		"lease":     func(x *config.LoadTarget) { x.ResetApproval.ExclusiveLease.Authority = "scenario" },
		"baseline":  func(x *config.LoadTarget) { x.ResetApproval.Baseline.ID = "" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := target
			grant := *target.ResetApproval
			bad.ResetApproval = &grant
			edit(&bad)
			if err := resolve(bad); err == nil {
				t.Fatal("unapproved reset preview")
			}
		})
	}
}

func loadTestParameters(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	p := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(`{"iterationsPerSecond":3,"maxVUs":6,"durationSeconds":30,"windowMs":1000,"stableMs":3000,
 "maxAgeMs":2000,"missingToleranceMs":0,"minStartsPerSecond":4,"maxDroppedPerWindow":0,
 "stopErrorBps":200,"minSuccessBps":9900,"maxP95Ms":120,"includeTimeouts":false}`), &p); err != nil {
		t.Fatal(err)
	}
	return p
}
