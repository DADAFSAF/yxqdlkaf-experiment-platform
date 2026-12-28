package capability

import (
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// RequiresObservedLoad distinguishes a measured stability gate from mere
// process readiness. Unknown versions cannot inherit an intervention contract.
func RequiresObservedLoad(ref contract.Ref) bool { return ref == NetworkLatencyRef }

// InterventionLoad accepts one measured pair and optionally one serial
// predecessor. Preview, admission and recovery must agree on the same graph.
func InterventionLoad(steps []planner.ExecutionStep) *planner.ExecutionStep {
	var load, fault, prep *planner.ExecutionStep
	for i := range steps {
		s := &steps[i]
		if s.ID == "" || s.StopAfter != nil {
			return nil
		}
		slot := &prep
		switch s.Capability {
		case HTTPLoadRef:
			slot = &load
		case NetworkLatencyRef:
			slot = &fault
		}
		if *slot != nil {
			return nil
		}
		*slot = s
	}
	if load == nil || fault == nil || load.ID == fault.ID {
		return nil
	}
	if latencySource(fault.Dependencies) != load.ID {
		return nil
	}
	if prep == nil {
		if len(load.Dependencies) != 0 {
			return nil
		}
	} else if prep.ID == load.ID || prep.ID == fault.ID || len(prep.Dependencies) != 0 ||
		len(load.Dependencies) != 1 || load.Dependencies[0] != (scenario.Dependency{Step: prep.ID, Gate: scenario.AfterSuccess}) {
		return nil
	}
	return load
}
