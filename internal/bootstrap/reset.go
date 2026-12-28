package bootstrap

import (
	"regexp"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

var infraMachineID = regexp.MustCompile("^[a-z][a-z0-9-]{0,31}$")

// resolveReset is side-effect free. Only the selected project registration
// supplies the approval, bindings and custody references, never scene JSON.
func (d recordingDeployment) resolveReset(e planner.Execution, request scenario.ResetRequest) (*planner.ResetPlan, error) {
	reject := func(detail string) (*planner.ResetPlan, error) {
		return nil, &planner.RelationshipError{Step: request.Step, Field: "reset", Detail: detail}
	}
	if d.load == nil {
		return reject("no registered load target")
	}
	target, ok := d.load.targets[request.Target.ID]
	if !ok || target.ProjectID != e.ProjectID || target.Revision != request.Target.Version ||
		target.Machine.ID != request.Machine.ID || target.Machine.Revision != request.Machine.Version ||
		target.ResetScope.ID != request.Scope.ID || target.ResetScope.Revision != request.Scope.Version ||
		!infraMachineID.MatchString(target.Machine.ID) {
		return reject("target, machine or reset scope is not registered at the requested version")
	}
	approval := target.ResetApproval
	if approval == nil || !validLoadResource(approval.Registration) || approval.ID != request.Approval.ID || approval.Revision != request.Approval.Version ||
		!validLoadResource(approval.ExclusiveLease) || !validLoadResource(approval.StorageClearance) || !validLoadResource(approval.Baseline) ||
		!loadDigest(approval.BindingSHA256) {
		return reject("no matching reset approval with exclusive use, storage clearance and readiness baseline")
	}
	for _, s := range e.Steps {
		if s.ID == request.Step {
			if s.Capability != capability.HTTPLoadRef || s.Target != targetIdentity(target.Registration) {
				return reject("the selected load target has changed")
			}
		} else if s.Capability != capability.NetworkLatencyRef {
			return reject("other operations have no registered preservation policy for this reset")
		}
	}
	if route := approval.Route; route != nil && (contract.RetiredExecutor(route.Executor.ID) || contract.RetiredProvider(route.Provider.ID)) {
		return reject("retired reset route")
	}
	var expected *contract.ResetBaseline
	if approval.ExpectedMount != nil {
		v := *approval.ExpectedMount
		expected = &v
	}
	return &planner.ResetPlan{ExpectedMount: expected,
		BindingSHA256: approval.BindingSHA256, Route: approval.Route,
		ResetView: planner.ResetView{
			Request: request, Volume: approval.Volume, ExclusiveLease: targetIdentity(approval.ExclusiveLease),
			StorageClearance: targetIdentity(approval.StorageClearance), Baseline: targetIdentity(approval.Baseline),
			ResetBudgetMS: approval.ResetBudgetMS, CheckBudgetMS: approval.CheckBudgetMS,
			Evidence: []planner.ResetEvidence{
				{Step: request.Step, Output: "summary", Contract: scenario.Ref{ID: "load-summary", Version: "v1"},
					Source: "execution_workspace", Destination: "artifact", Verify: "published_content"},
				{Step: request.Step, Output: "load_observation", Contract: scenario.Ref{ID: "load-window", Version: "v1"},
					Source: "live_stream", Destination: "run_events", Verify: "window_coverage"},
			},
		},
	}, nil
}
