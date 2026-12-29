package planner

import (
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// CheckFrozenInputs rechecks the original connections without selecting new providers.
func (e Execution) CheckFrozenInputs(directory *catalog.Catalog) error {
	steps := make([]scenario.Step, len(e.Steps))
	for i, s := range e.Steps {
		steps[i] = scenario.Step{ID: s.ID, Capability: s.Capability, Inputs: s.Inputs}
	}
	return checkInputContracts(directory, steps)
}

// Index all declarations first so forward references work in any display order.
func checkInputContracts(directory *catalog.Catalog, steps []scenario.Step) error {
	specs := make(map[string]contract.CapabilitySpec, len(steps))
	for _, step := range steps {
		if _, exists := specs[step.ID]; exists {
			return &RelationshipError{step.ID, "id", "repeated step key"}
		}
		entry, ok := directory.Capability(step.Capability)
		if !ok {
			return &RelationshipError{step.ID, "capability", "unknown capability version"}
		}
		specs[step.ID] = entry.Spec
	}
	for _, step := range steps {
		inputs := specs[step.ID].Inputs
		for _, slot := range inputs {
			if _, bound := step.Inputs[slot.Name]; !bound && !slot.Optional {
				return &RelationshipError{step.ID, "inputs." + slot.Name, "required input is missing"}
			}
		}
		for _, name := range sortedKeys(step.Inputs) {
			input, ok := slotType(inputs, name)
			if !ok {
				return &RelationshipError{step.ID, "inputs." + name, "undeclared input slot"}
			}
			src := step.Inputs[name]
			if src.Artifact != nil {
				// The adapter verifies the file kind and project against the artifact index.
				if !src.Artifact.Valid() || src.Step != "" || src.Output != "" {
					return &RelationshipError{step.ID, "inputs." + name, "expected one artifact version or one step output"}
				}
				continue
			}
			output, found := slotType(specs[src.Step].Outputs, src.Output)
			if !found || output != input || src.Step == step.ID {
				detail := fmt.Sprintf("expected another step's %s@%s output, got %s.%s", input.ID, input.Version, src.Step, src.Output)
				return &RelationshipError{step.ID, "inputs." + name, detail}
			}
		}
	}
	return nil
}

func slotType(slots []contract.Slot, name string) (contract.Ref, bool) {
	for _, slot := range slots {
		if slot.Name == name {
			return contract.Ref{ID: slot.Type, Version: slot.Version}, true
		}
	}
	return contract.Ref{}, false
}
