package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	duckdbtool "github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python/duckdb"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type comparisonSamples interface {
	HasComparisonSample(context.Context, contract.Ref, string) (bool, error)
}

type comparisonDeployment struct {
	unavailable bool
	disabled    map[string]bool
	environment string
	location    planner.TargetIdentity
	digest      string
	targets     map[string]config.ComparisonTarget
}

func configuredComparison(location config.Registration, settings *config.ComparisonSettings) (*comparisonDeployment, error) {
	if settings == nil {
		return nil, nil
	}
	if !validRegistration(location) || !loadDigest(settings.ToolSHA256) || len(settings.Targets) == 0 {
		return nil, errors.New("comparison preview requires a location, interpreter digest, and registered workspace")
	}
	result := &comparisonDeployment{location: targetIdentity(location), digest: settings.ToolSHA256, targets: make(map[string]config.ComparisonTarget)}
	if settings.Execution != nil {
		result.environment = settings.Execution.EnvironmentSHA256
		result.unavailable = settings.Execution.Unavailable
		result.disabled = settings.Execution.DisabledGenerators
	}
	for _, target := range settings.Targets {
		if !validRegistration(target.Registration) || strings.TrimSpace(target.ProjectID) == "" || result.targets[target.ID].ID != "" {
			return nil, errors.New("invalid or repeated comparison workspace")
		}
		if target.GeneratorSHA256 != "" && !loadDigest(target.GeneratorSHA256) {
			return nil, errors.New("invalid generator script digest")
		}
		result.targets[target.ID] = target
	}
	return result, nil
}

func (d *comparisonDeployment) resolve(step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	if d == nil || d.targets[step.Target].ID == "" {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "target", Detail: "target does not resolve to a registered comparison workspace"}
	}
	if d.unavailable {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "target", Detail: "tool unavailable on the registered target"}
	}
	if provider.Spec.Implementation != capability.ComparisonImplementation || provider.Spec.Executor != capability.NativeExecutor {
		return planner.StepMaterial{}, errors.New("comparison requires the registered DuckDB process binding")
	}
	mapping, err := capability.DecodeComparisonMapping(step.Parameters["mapping"])
	if err != nil {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "parameters.mapping", Detail: err.Error()}
	}
	mappingBytes, err := json.Marshal(mapping)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	intent, err := json.Marshal(capability.ComparisonIntent{Mapping: mappingBytes})
	if err != nil {
		return planner.StepMaterial{}, err
	}
	impl := contract.Ref{ID: capability.ComparisonImplementation, Version: "v1"}
	exec := contract.Ref{ID: capability.NativeExecutor, Version: "v1"}
	_, addon := duckdbtool.Adapter()
	digest, err := bindingDigest(impl, exec, provider, d.digest, addon)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	return planner.StepMaterial{
		AdapterContract: contract.Ref{ID: capability.ComparisonAdapter, Version: "v1"},
		Target:          targetIdentity(d.targets[step.Target].Registration),
		Binding: planner.ExecutionBinding{Provider: provider.Metadata, ProviderImplementation: impl, ExecutorImplementation: exec,
			EnvironmentSHA256: d.environment, ContractDigest: digest, ExecutionMode: "process", Location: d.location, ToolArtifactSHA256: d.digest, SupportArtifactSHA256: addon},
		BudgetMS: 60_000 + processEndBudgetMS,
		Outputs:  map[string]planner.Output{"result": {Availability: planner.AfterExit, RequiredForSuccess: true}},
		Intent:   intent,
	}, nil
}

func (d recordingDeployment) checkComparisonInputs(ctx context.Context, execution planner.Execution, step planner.ExecutionStep) error {
	samples, _ := d.samples.(comparisonSamples)
	for _, slot := range []string{"left", "right"} {
		source := step.Inputs[slot]
		ref := source.Artifact
		if ref == nil && source.Step != "" {
			idx := slices.IndexFunc(execution.Steps, func(upstream planner.ExecutionStep) bool {
				return upstream.ID == source.Step && upstream.Capability == capability.GeneratorRef && source.Output == "dataset"
			})
			if idx >= 0 {
				if source.Coverage != nil {
					batch, err := capability.ReadGeneratorIntent(execution.Steps[idx].Intent)
					if err != nil || source.Coverage.MinRows > batch.Rows || len(source.Coverage.RequiredKeys) > batch.Rows {
						return &planner.RelationshipError{Step: step.ID, Field: "inputs." + slot + ".coverage", Detail: "required dataset scope exceeds the producer request"}
					}
				}
				continue
			}
		}
		if ref == nil || samples == nil {
			return &planner.RelationshipError{Step: step.ID, Field: "inputs." + slot, Detail: "comparison preview requires a registered JSONL artifact version"}
		}
		available, err := samples.HasComparisonSample(ctx, *ref, execution.ProjectID)
		if err != nil {
			return err
		}
		if !available {
			return &planner.RelationshipError{Step: step.ID, Field: "inputs." + slot, Detail: "JSONL artifact version is unavailable for this project"}
		}
	}
	return nil
}

// ComparisonBinding returns the same process key as the frozen comparison plan.
func ComparisonBinding(directory *catalog.Catalog, tool string) (dispatch.Binding, error) {
	declaration, ok := directory.Provider(contract.Ref{ID: capability.ComparisonImplementation, Version: "v1"})
	if !ok {
		return dispatch.Binding{}, errors.New("comparison provider declaration missing")
	}
	_, addon := duckdbtool.Adapter()
	return processBinding(declaration, tool, addon)
}

func matchesComparisonIntent(frozen, current json.RawMessage) bool {
	var before, after capability.ComparisonIntent
	if json.Unmarshal(frozen, &before) != nil || json.Unmarshal(current, &after) != nil || before.Left != nil || before.Right != nil {
		return false
	}
	want, e1 := capability.DecodeComparisonMapping(before.Mapping)
	got, e2 := capability.DecodeComparisonMapping(after.Mapping)
	return e1 == nil && e2 == nil && slices.Equal(want.Keys, got.Keys) && slices.Equal(want.Fields, got.Fields)
}

func supportedComparisonBatch(plan planner.Execution) bool {
	if plan.ModelBudget != nil || len(plan.Steps) > 2 {
		return false
	}
	generated, comparisons := 0, 0
	for _, step := range plan.Steps {
		if step.StopAfter != nil {
			return false
		}
		if step.Capability == capability.GeneratorRef {
			generated++
		} else if step.Capability == capability.ComparisonRef {
			comparisons++
		} else {
			return false
		}
	}
	return generated <= 1 && comparisons <= 1
}

func (d *comparisonDeployment) resolveGenerator(step scenario.Step, declared contract.Provider) (planner.StepMaterial, error) {
	if d == nil || d.targets[step.Target].GeneratorSHA256 == "" {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "target", Detail: "no project data generator is registered"}
	}
	if d.unavailable || d.disabled[d.targets[step.Target].GeneratorSHA256] {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "target", Detail: "tool unavailable on the registered target"}
	}
	if declared.Spec.Implementation != capability.GeneratorImplementation || declared.Spec.Executor != capability.NativeExecutor {
		return planner.StepMaterial{}, errors.New("invalid project generator binding")
	}
	var intent capability.GeneratorIntent
	if json.Unmarshal(step.Parameters["rows"], &intent.Rows) != nil || json.Unmarshal(step.Parameters["keyField"], &intent.KeyField) != nil {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "parameters", Detail: "rows and keyField are required"}
	}
	raw, err := json.Marshal(intent)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	if _, err := capability.ReadGeneratorIntent(raw); err != nil {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "parameters", Detail: err.Error()}
	}
	target := d.targets[step.Target]
	binding, err := processBinding(declared, d.digest, target.GeneratorSHA256)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	return planner.StepMaterial{
		AdapterContract: contract.Ref{ID: capability.GeneratorImplementation, Version: "v1"},
		Target:          targetIdentity(target.Registration),
		Binding: planner.ExecutionBinding{Provider: declared.Metadata, ProviderImplementation: binding.Provider, ExecutorImplementation: binding.Executor,
			EnvironmentSHA256: d.environment, ContractDigest: binding.Digest, ExecutionMode: "process", Location: d.location, ToolArtifactSHA256: d.digest, SupportArtifactSHA256: target.GeneratorSHA256},
		BudgetMS: 60_000 + processEndBudgetMS, Outputs: map[string]planner.Output{"dataset": {Availability: planner.AfterExit, RequiredForSuccess: true}},
		Intent: raw,
	}, nil
}

// GeneratorBinding matches a registered project script to its frozen process contract.
func GeneratorBinding(directory *catalog.Catalog, tool, script string) (dispatch.Binding, error) {
	declaration, ok := directory.Provider(contract.Ref{ID: capability.GeneratorImplementation, Version: "v1"})
	if !ok {
		return dispatch.Binding{}, errors.New("generator provider declaration missing")
	}
	return processBinding(declaration, tool, script)
}
