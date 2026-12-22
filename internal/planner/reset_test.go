package planner

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestResetPlanValidation(t *testing.T) {
	id := func(s string) TargetIdentity {
		return TargetIdentity{Authority: "infra", ResourceID: s, Revision: "r1"}
	}
	ref := func(s string) scenario.Ref { return scenario.Ref{ID: s, Version: "r1"} }
	step := ExecutionStep{ID: "load", Target: id("service"), Binding: ExecutionBinding{Location: id("generator")},
		Resources: &StepResources{Machine: id("worker"), ResetScope: id("root")},
		Outputs: map[string]Output{
			"window":  {Availability: DuringOperation},
			"summary": {Availability: AfterExit, RequiredForSuccess: true},
			"cleanup": {Availability: AfterExit, RequiredForCleanup: true},
		}}
	plan := ResetPlan{BindingSHA256: strings.Repeat("aa", 32), ResetView: ResetView{
		Request: scenario.ResetRequest{Step: "load", Target: ref("service"), Machine: ref("worker"), Scope: ref("root"), Approval: ref("grant")},
		Volume:  "ubuntu_root", ExclusiveLease: id("lease"), StorageClearance: id("storage"), Baseline: id("baseline"), ResetBudgetMS: 1000, CheckBudgetMS: 2000,
		Evidence: []ResetEvidence{
			{Step: "load", Output: "window", Contract: ref("window"), Source: "live_stream", Destination: "run_events", Verify: "window_coverage"},
			{Step: "load", Output: "summary", Contract: ref("summary"), Source: "execution_workspace", Destination: "artifact", Verify: "published_content"},
			{Step: "load", Output: "cleanup", Contract: ref("cleanup"), Source: "execution_workspace", Destination: "artifact", Verify: "published_content"},
		},
	}}
	e := Execution{Steps: []ExecutionStep{step}}
	if err := plan.validate(e); err != nil {
		t.Fatal(err)
	}
	if legacy, err := json.Marshal(plan); err != nil || strings.Contains(string(legacy), "expected_mount") {
		t.Fatalf("unexpected baseline in old plan: %v", err)
	}
	for _, class := range []string{"root_lvm", "separate_lvm", "non_lvm"} {
		candidate := plan
		candidate.ExpectedMount = &contract.ResetBaseline{RootUUID: "root", MountStatus: class}
		if err := candidate.validate(e); err != nil {
			t.Fatalf("valid mount %s: %v", class, err)
		}
	}
	for name, change := range map[string]func(*ResetPlan){
		"empty_root": func(p *ResetPlan) { p.ExpectedMount = &contract.ResetBaseline{MountStatus: "root_lvm"} },
		"padded_root": func(p *ResetPlan) {
			p.ExpectedMount = &contract.ResetBaseline{RootUUID: " root", MountStatus: "root_lvm"}
		},
		"unknown_mount": func(p *ResetPlan) {
			p.ExpectedMount = &contract.ResetBaseline{RootUUID: "root", MountStatus: "unknown"}
		},
		"wrong_scope":        func(p *ResetPlan) { p.Request.Scope.Version = "r2" },
		"unknown_step":       func(p *ResetPlan) { p.Request.Step = "missing" },
		"wrong_volume":       func(p *ResetPlan) { p.Volume = "data" },
		"missing_approval":   func(p *ResetPlan) { p.Request.Approval = scenario.Ref{} },
		"missing_lease":      func(p *ResetPlan) { p.ExclusiveLease = TargetIdentity{} },
		"wrong_authority":    func(p *ResetPlan) { p.StorageClearance.Authority = "local" },
		"missing_baseline":   func(p *ResetPlan) { p.Baseline.Revision = "" },
		"bad_binding":        func(p *ResetPlan) { p.BindingSHA256 = "bad" },
		"missing_budget":     func(p *ResetPlan) { p.ResetBudgetMS = 0 },
		"overflow":           func(p *ResetPlan) { p.CheckBudgetMS = math.MaxInt64 },
		"missing_cleanup":    func(p *ResetPlan) { p.Evidence = p.Evidence[:2] },
		"missing_window":     func(p *ResetPlan) { p.Evidence = p.Evidence[1:] },
		"missing_contract":   func(p *ResetPlan) { p.Evidence[0].Contract.Version = "" },
		"wrong_verification": func(p *ResetPlan) { p.Evidence[1].Verify = "window_coverage" },
		"wrong_destination":  func(p *ResetPlan) { p.Evidence[0].Destination = "artifact" },
		"wrong_owner":        func(p *ResetPlan) { p.Evidence[0].Step = "other" },
		"duplicate":          func(p *ResetPlan) { p.Evidence = append(p.Evidence, p.Evidence[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := ResetPlan{ResetView: *plan.Public(), BindingSHA256: plan.BindingSHA256}
			change(&candidate)
			if err := candidate.validate(e); err == nil {
				t.Fatal("invalid reset plan accepted")
			}
		})
	}
	e.Steps[0].Binding.Location = id("worker")
	if err := plan.validate(e); err == nil {
		t.Fatal("generator selected as reset machine")
	}
}
