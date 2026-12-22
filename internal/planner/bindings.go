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
	StepID  string
	Binding Binding
	Outputs map[string]Output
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

	steps := make([]BoundStep, 0, len(definition.Steps))
	outputs := make(map[string]map[string]Output, len(definition.Steps))
	for _, step := range definition.Steps {
		candidateOutputs := make(map[contract.Ref]map[string]Output)
		binding, err := ResolveProvider(directory, step, func(provider contract.Provider) error {
			available, err := assess(step, provider)
			if err != nil {
				return fmt.Errorf("assess binding: %w", err)
			}
			candidateOutputs[provider.Metadata] = maps.Clone(available)
			return nil
		})
		if err != nil {
			return nil, err
		}
		available := candidateOutputs[binding.Provider.Metadata]
		steps = append(steps, BoundStep{StepID: step.ID, Binding: binding, Outputs: available})
		outputs[step.ID] = available
	}
	if err := ValidateRelationships(definition.Steps, outputs); err != nil {
		return nil, err
	}
	return steps, nil
}
