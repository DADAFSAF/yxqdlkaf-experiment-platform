package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	if err := d.checkComparisonTarget(step, provider); err != nil {
		return planner.StepMaterial{}, err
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

func (d *comparisonDeployment) checkComparisonTarget(step scenario.Step, provider contract.Provider) error {
	if d == nil || d.targets[step.Target].ID == "" {
		return &scenario.FieldError{Field: "target", Detail: "target does not resolve to a registered comparison workspace"}
	}
	if d.unavailable {
		return &scenario.FieldError{Field: "target", Detail: "tool unavailable on the registered target"}
	}
	if provider.Spec.Implementation != capability.ComparisonImplementation || provider.Spec.Executor != capability.NativeExecutor {
		return errors.New("comparison requires the registered DuckDB process binding")
	}
	return nil
}

func (d recordingDeployment) checkDatasetInputs(ctx context.Context, execution planner.Execution, step planner.ExecutionStep, slots ...string) error {
	samples, _ := d.samples.(comparisonSamples)
	for _, slot := range slots {
		source := step.Inputs[slot]
		ref := source.Artifact
		if ref == nil && source.Step != "" {
			idx := slices.IndexFunc(execution.Steps, func(upstream planner.ExecutionStep) bool {
				return upstream.ID == source.Step && upstream.Capability == capability.GeneratorRef && source.Output == "dataset"
			})
			if idx >= 0 {
				if err := checkGeneratorScope(execution.Steps[idx], step, slot); err != nil {
					return err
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

// ComparisonBindings uses the same adapter digest as the frozen plan.
func ComparisonBindings(directory *catalog.Catalog, tool string) ([]dispatch.Binding, error) {
	_, addon := duckdbtool.Adapter()
	return ProcessBindings(directory, capability.ComparisonImplementation, tool, addon)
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

// A replay without a scope can run independently. Once a dataset participates,
// even a missing scope on every replay must be diagnosed before freezing.
func checkSampleChain(directory *catalog.Catalog, plan planner.Execution) error {
	for _, step := range plan.Steps {
		for _, slot := range slices.Sorted(maps.Keys(step.Inputs)) {
			src := step.Inputs[slot]
			if err := planner.ValidateInputCoverage(step.ID, slot, src, step.Dependencies); err != nil {
				return err
			}
			if src.Coverage != nil && src.Output != "dataset" {
				return &planner.RelationshipError{Step: step.ID, Field: "inputs." + slot, Detail: "partial coverage requires a generated dataset"}
			}
		}
	}
	if slices.ContainsFunc(plan.Steps, func(step planner.ExecutionStep) bool {
		_, consumes := step.Inputs["dataset"]
		return consumes && (step.Capability == capability.GeneratorRef || step.Capability == capability.HTTPLoadRef)
	}) {
		return checkScriptDatasets(plan)
	}
	for _, step := range plan.Steps {
		_, scoped := step.Inputs["scope"]
		if step.Capability == capability.GeneratorRef || step.Capability == capability.ComparisonRef ||
			(scoped && replayContract(directory, step.Capability)) {
			return validateComparisonBatch(directory, plan)
		}
	}
	return nil
}

// A report has one comparison result. Its named inputs may come from
// independent producers, each with its own immutable output and coverage.
func checkGeneratorScope(producer, step planner.ExecutionStep, slot string) error {
	source := step.Inputs[slot]
	if source.Coverage != nil {
		batch, err := capability.ReadGeneratorIntent(producer.Intent)
		if err != nil || source.Coverage.MinRows > batch.Rows || len(source.Coverage.RequiredKeys) > batch.Rows {
			return &planner.RelationshipError{Step: step.ID, Field: "inputs." + slot + ".coverage", Detail: "required dataset scope exceeds the producer request"}
		}
	}
	return nil
}

func validateComparisonBatch(directory *catalog.Catalog, plan planner.Execution) error {
	if err := checkComparisonShape(directory, plan); err != nil {
		return err
	}
	generated := map[string]bool{}
	var comparison *planner.ExecutionStep
	var replays []*planner.ExecutionStep
	for i := range plan.Steps {
		step := &plan.Steps[i]
		if step.StopAfter != nil {
			return &planner.RelationshipError{Step: step.ID, Field: "stop_after", Detail: "data batch cannot use a stop condition"}
		}
		switch {
		case step.Capability == capability.GeneratorRef:
			if generated[step.ID] {
				return &planner.RelationshipError{Step: step.ID, Field: "id", Detail: "duplicate dataset producer"}
			}
			generated[step.ID] = true
		case replayContract(directory, step.Capability):
			replays = append(replays, step)
		case step.Capability == capability.ComparisonRef:
			if comparison != nil {
				return &planner.RelationshipError{Step: step.ID, Field: "capability", Detail: "only one comparison per report"}
			}
			comparison = step
		default:
			return &planner.RelationshipError{Step: step.ID, Field: "capability", Detail: "unsupported step in data batch"}
		}
	}
	return checkComparisonLinks(plan, replays, comparison, generated)
}

func checkComparisonShape(directory *catalog.Catalog, plan planner.Execution) error {
	if len(plan.Steps) == 0 {
		return errors.New("empty data batch")
	}
	if plan.ModelBudget != nil {
		return &planner.RelationshipError{Field: "model_budget", Detail: "data batch cannot use a model budget"}
	}
	// Diagnose the consumer even when its recorder precedes it in the plan.
	// Standalone recording and replay do not enter this sample-chain check.
	for _, step := range plan.Steps {
		if step.Inputs["sample"].Step != "" && replayContract(directory, step.Capability) {
			return &planner.RelationshipError{Step: step.ID, Field: "inputs.sample", Detail: "scoped replay requires a pre-recorded capture file version"}
		}
	}
	return nil
}

func checkComparisonLinks(plan planner.Execution, replays []*planner.ExecutionStep, comparison *planner.ExecutionStep, generated map[string]bool) error {
	if len(replays) > 0 {
		if comparison == nil {
			return &planner.RelationshipError{Step: replays[0].ID, Field: "inputs.scope", Detail: "a sample chain requires a comparison after replay"}
		}
		if err := checkReplayInputs(plan, replays, *comparison, generated); err != nil {
			return err
		}
	}
	if len(generated) <= 1 {
		return nil
	}
	if comparison == nil {
		return errors.New("multiple dataset producers require a comparison")
	}
	for _, slot := range []string{"left", "right"} {
		src := comparison.Inputs[slot]
		if src.Output == "dataset" && src.Artifact == nil {
			delete(generated, src.Step)
		}
	}
	for _, step := range plan.Steps {
		if generated[step.ID] {
			return &planner.RelationshipError{Step: step.ID, Field: "outputs.dataset", Detail: "dataset must be connected to the comparison"}
		}
	}
	return nil
}

func checkReplayInputs(plan planner.Execution, replays []*planner.ExecutionStep, comparison planner.ExecutionStep, generated map[string]bool) error {
	expected, actual := comparison.Inputs["left"], comparison.Inputs["right"]
	if !generated[expected.Step] || expected.Output != "dataset" || expected.Artifact != nil {
		return &planner.RelationshipError{Step: comparison.ID, Field: "inputs.left", Detail: "expected the generated replay dataset"}
	}
	if !generated[actual.Step] || actual.Step == expected.Step || actual.Output != "dataset" || actual.Artifact != nil {
		return &planner.RelationshipError{Step: comparison.ID, Field: "inputs.right", Detail: "expected a separate query dataset from this run"}
	}
	if actual.Coverage != nil {
		return &planner.RelationshipError{Step: comparison.ID, Field: "inputs.right.coverage", Detail: "query dataset must be complete"}
	}
	required := successPredecessors(plan, actual.Step)
	for _, s := range replays {
		src := s.Inputs["scope"]
		if src.Step != expected.Step || src.Output != expected.Output || src.Artifact != nil {
			return &planner.RelationshipError{Step: s.ID, Field: "inputs.scope", Detail: "use the same generated dataset as comparison left"}
		}
		if !required[s.ID] {
			return &planner.RelationshipError{Step: actual.Step, Field: "dependencies", Detail: "query must wait for successful replay: " + s.ID}
		}
	}
	return nil
}

// Follow success edges backwards from the query, including serial and parallel replays.
func successPredecessors(plan planner.Execution, query string) map[string]bool {
	steps := make(map[string][]scenario.Dependency, len(plan.Steps))
	for _, s := range plan.Steps {
		steps[s.ID] = s.Dependencies
	}
	required := map[string]bool{}
	queue := []string{query}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if required[id] {
			continue
		}
		required[id] = true
		for _, dep := range steps[id] {
			if dep.Gate == scenario.AfterSuccess {
				queue = append(queue, dep.Step)
			}
		}
	}
	return required
}

func (d *comparisonDeployment) checkGeneratorTarget(step scenario.Step, declared contract.Provider) error {
	if d == nil || d.targets[step.Target].GeneratorSHA256 == "" {
		return &scenario.FieldError{Field: "target", Detail: "no project data generator is registered"}
	}
	if d.unavailable || d.disabled[d.targets[step.Target].GeneratorSHA256] {
		return &scenario.FieldError{Field: "target", Detail: "tool unavailable on the registered target"}
	}
	if declared.Spec.Implementation != capability.GeneratorImplementation || declared.Spec.Executor != capability.NativeExecutor {
		return errors.New("invalid project generator binding")
	}
	return nil
}

func (d *comparisonDeployment) resolveGenerator(step scenario.Step, declared contract.Provider) (planner.StepMaterial, error) {
	if err := d.checkGeneratorTarget(step, declared); err != nil {
		return planner.StepMaterial{}, err
	}
	raw, err := generatorPayload(step)
	if err != nil {
		return planner.StepMaterial{}, err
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

func generatorPayload(step scenario.Step) ([]byte, error) {
	var intent capability.GeneratorIntent
	intent.DatasetStep = step.Inputs["dataset"].Step
	var err error
	intent.Script, intent.Template, err = capability.ProjectInputs(step)
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(step.Parameters["rows"], &intent.Rows) != nil || json.Unmarshal(step.Parameters["keyField"], &intent.KeyField) != nil {
		return nil, &scenario.FieldError{Field: "parameters", Detail: "rows and keyField are required"}
	}
	raw, err := json.Marshal(intent)
	if err != nil {
		return nil, err
	}
	if _, err := capability.ReadGeneratorIntent(raw); err != nil {
		return nil, &scenario.FieldError{Field: "parameters", Detail: err.Error()}
	}
	return raw, nil
}

// GeneratorBindings binds each matching declaration to the pinned project script.
func GeneratorBindings(directory *catalog.Catalog, tool, script string) ([]dispatch.Binding, error) {
	return ProcessBindings(directory, capability.GeneratorImplementation, tool, script)
}

type projectFiles interface {
	ProjectFile(context.Context, string, contract.Ref, contract.Ref, string) ([]byte, error)
}

type previewFileKey struct {
	project, suffix string
	ref, kind       contract.Ref
}

// Cache only successful reads within one validation. Target checks and
// content checks still run separately for each consuming step.
func (d recordingDeployment) readProjectFile(ctx context.Context, files projectFiles, project string, ref, kind contract.Ref, suffix string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := previewFileKey{project, suffix, ref, kind}
	if data, ok := d.files[key]; ok {
		return data, nil
	}
	data, err := files.ProjectFile(ctx, project, ref, kind, suffix)
	if err == nil && len(data) > 0 && d.files != nil {
		d.files[key] = data
	}
	return data, err
}

type projectInputs struct {
	script, template contract.Ref
	matches          func([]byte) bool
}

// Only open files after the selected target has passed the scenario's project check.
func (d recordingDeployment) checkProjectFiles(ctx context.Context, project, suffix string, step planner.ExecutionStep, in projectInputs) error {
	script, template := in.script, in.template
	if !script.Valid() && !template.Valid() {
		return nil
	}
	files, ok := d.samples.(projectFiles)
	if !ok {
		return &planner.RelationshipError{Step: step.ID, Field: "inputs", Detail: "project files unavailable"}
	}
	if script.Valid() {
		data, err := d.readProjectFile(ctx, files, project, script, capability.ProjectScriptRef, suffix)
		if err != nil {
			return err
		}
		if len(data) == 0 || fmt.Sprintf("%x", sha256.Sum256(data)) != step.Binding.SupportArtifactSHA256 {
			return &planner.RelationshipError{Step: step.ID, Field: "inputs.script", Detail: "project script unavailable or not approved for this target"}
		}
	}
	return d.checkTemplate(ctx, files, project, step, in)
}

func (d recordingDeployment) checkTemplate(ctx context.Context, files projectFiles, project string, step planner.ExecutionStep, in projectInputs) error {
	template, matches := in.template, in.matches
	if template.Valid() {
		data, err := d.readProjectFile(ctx, files, project, template, capability.ParameterTemplateRef, ".json")
		if err != nil {
			return err
		}
		if !matches(data) {
			return &planner.RelationshipError{Step: step.ID, Field: "inputs.template", Detail: "template must match effective parameters exactly"}
		}
	}
	return nil
}
