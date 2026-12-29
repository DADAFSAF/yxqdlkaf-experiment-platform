package bootstrap

import (
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// The Planner already checks cycles, slot types and control dependencies.
// Here we restrict actual file readers to the registered script contracts.
func checkScriptDatasets(plan planner.Execution) error {
	producers := make(map[string]bool)
	hasSink := false
	for _, step := range plan.Steps {
		if step.StopAfter != nil || plan.ModelBudget != nil || plan.Reset != nil {
			return &planner.RelationshipError{Step: step.ID, Field: "capability", Detail: "unsupported lifecycle for script dataset batch"}
		}
		switch step.Capability {
		case capability.GeneratorRef:
			producers[step.ID] = true
		case capability.ComparisonRef, capability.HTTPLoadRef:
			if hasSink {
				return &planner.RelationshipError{Step: step.ID, Field: "capability", Detail: "expected at most one load or comparison"}
			}
			hasSink = true
		default:
			return &planner.RelationshipError{Step: step.ID, Field: "capability", Detail: "incompatible with script dataset batch"}
		}
	}
	consumed := make(map[string]bool)
	for _, step := range plan.Steps {
		if step.Capability == capability.ComparisonRef {
			connected := false
			for _, slot := range []string{"left", "right"} {
				input := step.Inputs[slot]
				if input.Artifact == nil && input.Output == "dataset" && producers[input.Step] {
					consumed[input.Step] = true
					connected = true
				}
			}
			if !connected {
				return &planner.RelationshipError{Step: step.ID, Field: "inputs", Detail: "comparison must read a dataset from this run"}
			}
			continue
		}
		source, ok := step.Inputs["dataset"]
		if !ok && step.Capability == capability.GeneratorRef {
			continue
		}
		if !producers[source.Step] || source.Step == step.ID || source.Output != "dataset" || source.Artifact != nil {
			return &planner.RelationshipError{Step: step.ID, Field: "inputs.dataset", Detail: "select a generator output from this run"}
		}
		consumed[source.Step] = true
	}
	for _, step := range plan.Steps {
		if !producers[step.ID] || consumed[step.ID] {
			continue
		}
		if _, derived := step.Inputs["dataset"]; !derived {
			return &planner.RelationshipError{Step: step.ID, Field: "outputs.dataset", Detail: "unconnected generator in dataset batch"}
		}
	}
	return nil
}
