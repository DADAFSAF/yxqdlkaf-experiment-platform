package planner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// ScenarioReader loads a saved, exact scenario version for preview.
type ScenarioReader interface {
	Find(context.Context, scenario.Ref) (scenario.Definition, error)
}

// PreviewRequest identifies a saved version and explicit parameter overrides.
type PreviewRequest struct {
	BudgetMS    *int64
	Targets     map[string]string
	ModelBudget *ModelBudget
	Scenario    scenario.Ref
	Overrides   map[string]map[string]json.RawMessage
}

// StepMaterial holds deployment- and Adapter-derived data for a candidate.
type StepMaterial struct {
	Resources       *StepResources
	Limits          map[string]int64
	AdapterContract contract.Ref
	Target          TargetIdentity
	Binding         ExecutionBinding
	BudgetMS        int64
	Outputs         map[string]Output
	Intent          json.RawMessage
	Cleanup         json.RawMessage
}

// PreviewResult describes the confirmed plan and its effective values.
type PreviewResult struct {
	Eligibility  Eligibility
	Reset        *ResetView
	BudgetMS     int64
	BudgetSource ParameterSource
	ModelBudget  *ModelBudget
	Limits       map[string]map[string]int64
	PlanRef
	Bindings   []BoundStep
	Parameters map[string]map[string]EffectiveParameter
}

// PreviewService prepares and stores a plan under a single preview generation.
// The candidate resolver and whole-plan check must be side-effect free.
type PreviewService struct {
	InitialRule      func([]ExecutionStep) string
	ResolveReset     func(Execution, scenario.ResetRequest) (*ResetPlan, error)
	Scenarios        ScenarioReader
	Catalog          *catalog.Catalog
	Freezer          Freezer
	Policies         map[contract.Ref]ParameterPolicy
	ResolveCandidate func(context.Context, scenario.Step, contract.Provider) (StepMaterial, error)
	CanExecute       func(Execution) bool
	CheckExecution   func(context.Context, Execution) error
}

// Preview loads the requested source and freezes only the selected bindings.
func (s PreviewService) Preview(ctx context.Context, request PreviewRequest, budgetMS int64, rules json.RawMessage) (PreviewResult, error) {
	if s.Catalog == nil || s.Scenarios == nil || s.ResolveCandidate == nil || s.CheckExecution == nil {
		return PreviewResult{}, errors.New("preview requires scenario storage, catalog and binding validators")
	}
	if !request.Scenario.Valid() {
		return PreviewResult{}, errors.New("preview requires an exact scenario version")
	}
	var result PreviewResult
	ref, err := s.Freezer.Preview(ctx, func(ctx context.Context) (contract.Ref, Execution, error) {
		definition, err := s.Scenarios.Find(ctx, request.Scenario)
		if err != nil {
			return contract.Ref{}, Execution{}, fmt.Errorf("read preview source: %w", err)
		}
		if definition.Ref != request.Scenario {
			return contract.Ref{}, Execution{}, errors.New("scenario storage returned the wrong source version")
		}
		if len(request.Targets) > 0 {
			definition.Steps = append([]scenario.Step(nil), definition.Steps...)
			applied := 0
			for i, s := range definition.Steps {
				if target, ok := request.Targets[s.ID]; ok && target != "" {
					definition.Steps[i].Target = target
					applied++
				}
			}
			if applied != len(request.Targets) {
				return contract.Ref{}, Execution{}, &RelationshipError{Field: "target_overrides", Detail: "empty target or unknown step"}
			}
		}
		resolved, effective, err := s.resolveParameters(definition, request.Overrides)
		if err != nil {
			return contract.Ref{}, Execution{}, err
		}
		steps, bindings, err := s.bind(ctx, resolved, effective)
		if err != nil {
			return contract.Ref{}, Execution{}, err
		}
		effectiveBudget := budgetMS
		budgetSource := FromDefault
		if resolved.BudgetMS != nil {
			effectiveBudget = *resolved.BudgetMS
			budgetSource = FromScenario
		}
		if request.BudgetMS != nil {
			effectiveBudget = *request.BudgetMS
			budgetSource = FromOverride
		}
		execution := Execution{SchemaVersion: PlanSchemaVersion, ProjectID: resolved.ProjectID, BudgetMS: effectiveBudget, Rules: rules, Steps: steps}
		if s.InitialRule != nil {
			execution.EvaluationRule = s.InitialRule(steps)
		}
		execution.ModelBudget = request.ModelBudget
		if execution.ModelBudget == nil {
			execution.ModelBudget = resolved.ModelBudget
		}
		if execution.ModelBudget == nil {
			var total int64
			for _, step := range steps {
				total += step.Limits["model_calls"]
			}
			if total > 0 {
				execution.ModelBudget = &ModelBudget{Limit: total}
			}
		}
		if request := resolved.Reset; request != nil {
			if s.ResolveReset == nil {
				return contract.Ref{}, Execution{}, &RelationshipError{Step: request.Step, Field: "reset", Detail: "no independent reset tool and site verifier registered"}
			}
			execution.Reset, err = s.ResolveReset(execution, *request)
			if err != nil {
				return contract.Ref{}, Execution{}, err
			}
			if execution.Reset == nil || execution.Reset.Request != *request {
				return contract.Ref{}, Execution{}, &RelationshipError{Step: request.Step, Field: "reset", Detail: "reset request was not bound to the selected target"}
			}
		}
		result.ModelBudget = execution.ModelBudget
		result.BudgetMS, result.BudgetSource = execution.BudgetMS, budgetSource
		if err := validateExecution(execution); err != nil {
			return contract.Ref{}, Execution{}, err
		}
		if execution.Reset != nil {
			if err := s.checkResetContracts(execution); err != nil {
				return contract.Ref{}, Execution{}, err
			}
			result.Reset = execution.Reset.Public()
		}
		if err := s.CheckExecution(ctx, execution); err != nil {
			return contract.Ref{}, Execution{}, err
		}
		execution.Eligibility = PreviewOnly
		if s.CanExecute != nil && s.CanExecute(execution) {
			execution.Eligibility = Executable
		}
		result.Eligibility = execution.Eligibility
		result.Bindings, result.Parameters = bindings, effective
		result.Limits = make(map[string]map[string]int64)
		for _, step := range steps {
			if len(step.Limits) != 0 {
				result.Limits[step.ID] = step.Limits
			}
		}
		return resolved.Ref, execution, nil
	})
	if err != nil {
		return PreviewResult{}, err
	}
	result.PlanRef = ref
	return result, nil
}

func (s PreviewService) resolveParameters(definition scenario.Definition, overrides map[string]map[string]json.RawMessage) (scenario.Definition, map[string]map[string]EffectiveParameter, error) {
	steps := make([]scenario.Step, 0, len(definition.Steps))
	resolved := make(map[string]map[string]EffectiveParameter, len(definition.Steps))
	for _, step := range definition.Steps {
		if _, seen := resolved[step.ID]; seen {
			return scenario.Definition{}, nil, &RelationshipError{Step: step.ID, Field: "id", Detail: "duplicate step key"}
		}
		capability, ok := s.Catalog.Capability(step.Capability)
		if !ok {
			return scenario.Definition{}, nil, &RelationshipError{Step: step.ID, Field: "capability", Detail: "unknown capability version"}
		}
		values, err := ResolveParameters(step.ID, capability.Spec.Parameters, step.Parameters, overrides[step.ID], s.Policies[step.Capability])
		if err != nil {
			return scenario.Definition{}, nil, err
		}
		step.Parameters = make(map[string]json.RawMessage, len(values))
		for name, value := range values {
			step.Parameters[name] = append(json.RawMessage(nil), value.Value...)
		}
		resolved[step.ID] = values
		steps = append(steps, step)
	}
	for _, key := range sortedKeys(overrides) {
		if _, exists := resolved[key]; !exists {
			return scenario.Definition{}, nil, &RelationshipError{Step: key, Field: "overrides", Detail: "unknown step key"}
		}
	}
	definition.Steps = steps
	return definition, resolved, nil
}

func (s PreviewService) bind(ctx context.Context, definition scenario.Definition, effective map[string]map[string]EffectiveParameter) ([]ExecutionStep, []BoundStep, error) {
	candidates := make(map[string]map[contract.Ref]StepMaterial, len(definition.Steps))
	bindings, err := PrepareBindings(s.Catalog, definition, func(step scenario.Step, provider contract.Provider) (map[string]Output, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		material, err := s.ResolveCandidate(ctx, step, provider)
		if stopped := ctx.Err(); stopped != nil {
			return nil, stopped
		}
		if err != nil {
			return nil, err
		}
		if material.Binding.Provider != provider.Metadata {
			return nil, errors.New("resolved binding identity differs from candidate")
		}
		if candidates[step.ID] == nil {
			candidates[step.ID] = make(map[contract.Ref]StepMaterial)
		}
		candidates[step.ID][provider.Metadata] = material
		return material.Outputs, nil
	})
	if err != nil {
		return nil, nil, err
	}
	steps := make([]ExecutionStep, 0, len(bindings))
	for i, binding := range bindings {
		source := definition.Steps[i]
		material := candidates[binding.StepID][binding.Binding.Provider.Metadata]
		parameters := make(map[string]FrozenParameter, len(effective[source.ID]))
		for name, value := range effective[source.ID] {
			parameters[name] = FrozenParameter{
				Value: value.Value, Unit: value.Unit, HardBounds: s.Policies[source.Capability].HardBounds[name],
			}
		}
		steps = append(steps, ExecutionStep{
			Basis: binding.Binding.Basis, Origin: source.Origin, ID: source.ID, Capability: source.Capability, AdapterContract: material.AdapterContract,
			Target: material.Target, Binding: material.Binding, BudgetMS: material.BudgetMS, Parameters: parameters, Limits: material.Limits,
			Inputs: source.Inputs, Outputs: binding.Outputs, Dependencies: source.Dependencies, StopAfter: source.StopAfter,
			Resources: material.Resources, Intent: material.Intent, Cleanup: material.Cleanup,
		})
	}
	return steps, bindings, nil
}
