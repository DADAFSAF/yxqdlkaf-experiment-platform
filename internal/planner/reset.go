package planner

import (
	"slices"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// ResetView exposes pinned references and the evidence obligations, without
// the Infra machine fingerprint. None of these references prove current readiness.
type ResetView struct {
	Request          scenario.ResetRequest `json:"request"`
	Volume           string                `json:"volume"`
	ExclusiveLease   TargetIdentity        `json:"exclusive_lease"`
	StorageClearance TargetIdentity        `json:"storage_clearance"`
	Baseline         TargetIdentity        `json:"baseline"`
	ResetBudgetMS    int64                 `json:"reset_budget_ms"`
	CheckBudgetMS    int64                 `json:"check_budget_ms"`
	Evidence         []ResetEvidence       `json:"evidence"`
}

// ResetEvidence names a mandatory producer output and where it must be verified.
type ResetEvidence struct {
	Contract    contract.Ref `json:"contract"`
	Source      string       `json:"source"`
	Verify      string       `json:"verify"`
	Step        string       `json:"step"`
	Output      string       `json:"output"`
	Destination string       `json:"destination"`
}

func (r ResetEvidence) compatible(a Availability) bool {
	switch a {
	case DuringOperation:
		return r.Source == "live_stream" && r.Destination == "run_events" && r.Verify == "window_coverage"
	case AfterExit:
		return r.Source == "execution_workspace" && r.Destination == "artifact" && r.Verify == "published_content"
	}
	return false
}

// checkResetContracts checks the selected producer against the live catalog
// once, at freeze time. Historical plans keep the exact frozen contracts.
func (s PreviewService) checkResetContracts(e Execution) error {
	for _, step := range e.Steps {
		if step.ID != e.Reset.Request.Step {
			continue
		}
		decl, ok := s.Catalog.Capability(step.Capability)
		for _, item := range e.Reset.Evidence {
			slot := contract.Slot{Name: item.Output, Type: item.Contract.ID, Version: item.Contract.Version}
			if !ok || !slices.Contains(decl.Spec.Outputs, slot) {
				return &RelationshipError{Step: step.ID, Field: "reset", Detail: "evidence contract differs from registered output " + item.Output}
			}
		}
		return nil
	}
	return &RelationshipError{Step: e.Reset.Request.Step, Field: "reset", Detail: "unknown evidence producer"}
}

// ResetPlan participates in the execution digest. BindingSHA256 stays private.
type ResetPlan struct {
	ExpectedMount *contract.ResetBaseline `json:"expected_mount,omitempty"`
	Route         *contract.ResetRoute    `json:"route,omitempty"`
	ResetView
	BindingSHA256 string `json:"binding_sha256"`
}

// Public returns a plan projection shared by preview, history and retries.
func (p *ResetPlan) Public() *ResetView {
	if p == nil {
		return nil
	}
	view := p.ResetView
	view.Evidence = slices.Clone(p.Evidence)
	return &view
}

func matchesInfra(t TargetIdentity, ref scenario.Ref) bool {
	return t.Authority == "infra" && ref.Valid() && t.ResourceID == ref.ID && t.Revision == ref.Version
}

func (p *ResetPlan) validate(e Execution) error {
	invalid := func(detail string) error {
		return &RelationshipError{Step: p.Request.Step, Field: "reset", Detail: detail}
	}
	if p.Route != nil && (!p.Route.Provider.Valid() || !p.Route.Executor.Valid()) {
		return invalid("reset route needs both implementation versions")
	}
	if b := p.ExpectedMount; b != nil {
		if b.RootUUID == "" || strings.TrimSpace(b.RootUUID) != b.RootUUID || len(b.RootUUID) > 128 ||
			(b.MountStatus != "root_lvm" && b.MountStatus != "separate_lvm" && b.MountStatus != "non_lvm") {
			return invalid("invalid expected root UUID or mount class")
		}
	}
	if !common.ValidBudgetMS(p.ResetBudgetMS) || !common.ValidBudgetMS(p.CheckBudgetMS) ||
		p.Volume != "ubuntu_root" || !validDigest(p.BindingSHA256) || !p.Request.Approval.Valid() {
		return invalid("invalid root volume, approval, fingerprint or independent cleanup budgets")
	}
	for _, ref := range []TargetIdentity{p.ExclusiveLease, p.StorageClearance, p.Baseline} {
		if ref.Authority != "infra" || !ref.valid() {
			return invalid("missing exclusive use, storage clearance or readiness baseline")
		}
	}
	var original *ExecutionStep
	for i := range e.Steps {
		if e.Steps[i].ID == p.Request.Step {
			original = &e.Steps[i]
		}
	}
	if original == nil || original.Resources == nil || !matchesInfra(original.Target, p.Request.Target) ||
		!matchesInfra(original.Resources.Machine, p.Request.Machine) || !matchesInfra(original.Resources.ResetScope, p.Request.Scope) ||
		original.Binding.Location.ResourceID == p.Request.Machine.ID {
		return invalid("reset selection differs from the original target, machine or scope")
	}
	if len(p.Evidence) == 0 {
		return invalid("missing evidence requirements")
	}
	seen := map[string]bool{}
	for _, item := range p.Evidence {
		output, exists := original.Outputs[item.Output]
		if item.Step != original.ID || !exists || seen[item.Output] ||
			!item.Contract.Valid() || !item.compatible(output.Availability) {
			return invalid("unknown, duplicated or incompatible evidence requirement")
		}
		seen[item.Output] = true
	}
	for name, o := range original.Outputs {
		if (o.RequiredForSuccess || o.RequiredForCleanup || o.Availability == DuringOperation) && !seen[name] {
			return invalid("mandatory producer evidence missing")
		}
	}
	return nil
}
