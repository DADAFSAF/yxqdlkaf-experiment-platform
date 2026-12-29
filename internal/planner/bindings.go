package planner

import (
	"errors"
	"fmt"
	"maps"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// BoundStep records the declaration and output phases selected for one step.
type BoundStep struct {
	Origin       *scenario.Origin
	Inputs       map[string]scenario.Source
	Dependencies []scenario.Dependency
	StopAfter    *scenario.Dependency
	StepID       string
	Binding      Binding
	Outputs      map[string]Output
}

// PrepareBindings resolves and validates bindings for the expanded scenario.
// The assessor returns the actual output contract after checking a candidate
// against the step's resolved inputs and target. It must be side-effect free.
// Returned output maps belong to the caller. The caller must still perform
// remaining plan checks and persist the resulting snapshot before submission.
func PrepareBindings(
	directory *catalog.Catalog,
	definition scenario.Definition,
	assess func(scenario.Step, contract.Provider) (map[string]Output, error),
) ([]BoundStep, error) {
	if err := definition.ValidateProject(); err != nil {
		return nil, err
	}
	if !definition.Ref.Valid() {
		return nil, errors.New("prepare bindings: scenario version is required")
	}
	if directory == nil || assess == nil {
		return nil, errors.New("prepare bindings: catalog and binding assessor are required")
	}
	if len(definition.Steps) == 0 {
		return nil, errors.New("prepare bindings: at least one step is required")
	}

	if err := checkInputContracts(directory, definition.Steps); err != nil {
		return nil, err
	}
	requirements := outputRequirements(definition.Steps)
	steps := make([]BoundStep, 0, len(definition.Steps))
	outputs := make(map[string]map[string]Output, len(definition.Steps))
	for _, step := range definition.Steps {
		candidateOutputs := make(map[contract.Ref]map[string]Output)
		binding, err := ResolveProvider(directory, step, func(provider contract.Provider) error {
			available, err := assess(step, provider)
			if err != nil {
				return fmt.Errorf("assess binding: %w", err)
			}
			for _, need := range requirements[step.ID] {
				o, ok := available[need.output]
				if !ok {
					return fmt.Errorf("missing output %s required by %s", need.output, need.consumer)
				}
				if need.live && o.Availability != DuringOperation {
					return fmt.Errorf("output %s required while_running by %s, available %s", need.output, need.consumer, o.Availability)
				}
			}
			candidateOutputs[provider.Metadata] = maps.Clone(available)
			return nil
		})
		if err != nil {
			return nil, err
		}
		available := candidateOutputs[binding.Provider.Metadata]
		steps = append(steps, BoundStep{StepID: step.ID, Origin: step.Origin, Inputs: step.Inputs, Dependencies: step.Dependencies, StopAfter: step.StopAfter, Binding: binding, Outputs: available})
		outputs[step.ID] = available
	}
	if err := ValidateRelationships(definition.Steps, outputs); err != nil {
		return nil, err
	}
	return steps, nil
}

type outputRequirement struct {
	output, consumer string
	live             bool
}

// Index direct consumption before comparing candidates. Whole-plan constraints
// (cycles, capacity, staging) are checked only after selection, without fallback.
func outputRequirements(steps []scenario.Step) map[string][]outputRequirement {
	required := make(map[string][]outputRequirement)
	for _, s := range steps {
		if len(s.Inputs) == 0 {
			continue
		}
		live := make(map[string]bool)
		for _, dep := range s.Dependencies {
			if dep.Gate == scenario.WhileRunning {
				live[dep.Step] = true
			}
		}
		for _, name := range sortedKeys(s.Inputs) {
			src := s.Inputs[name]
			if src.Artifact != nil || src.Step == "" || src.Output == "" {
				continue
			}
			required[src.Step] = append(required[src.Step], outputRequirement{output: src.Output, consumer: s.ID + ".inputs." + name, live: live[src.Step]})
		}
	}
	return required
}
