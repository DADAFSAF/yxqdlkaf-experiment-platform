package bootstrap

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// Each adapter owns materialization, project checks and revalidation of its
// frozen intent. Preview-only adapters have no admission or matching hook.
type previewAdapter struct {
	restoreLimits    func(*recordingDeployment, planner.ExecutionStep)
	tools            map[string]common.Tool // Implementation key to tool, independent of declaration aliases.
	executor         string
	resolve          func(recordingDeployment, context.Context, scenario.Step, contract.Provider) (planner.StepMaterial, error)
	check            func(recordingDeployment, context.Context, planner.Execution, planner.ExecutionStep) error
	admit            func(*catalog.Catalog, config.PreviewSettings, planner.Execution, planner.ExecutionStep) bool
	matches          func(planner.ExecutionStep, planner.StepMaterial) bool
	ownsDependencies bool
	previewOnly      bool
}

func (a previewAdapter) supports(p contract.Provider) bool {
	return p.Spec.Executor == a.executor && a.tools[p.Spec.Implementation].Kind() != common.UnsupportedTool &&
		!contract.RetiredProvider(p.Metadata.ID) && !contract.RetiredProvider(p.Spec.Implementation) && !contract.RetiredExecutor(p.Spec.Executor)
}

// The catalog and plan checks must use the same implementation allowlist.
func registeredImplementations() []string {
	keys := make(map[string]struct{})
	for _, adapter := range previewAdapters {
		for implementation, tool := range adapter.tools {
			if tool.Kind() != common.UnsupportedTool {
				keys[implementation] = struct{}{}
			}
		}
	}
	return slices.Sorted(maps.Keys(keys))
}

func (a previewAdapter) complete() bool {
	if len(a.tools) == 0 || a.executor == "" || a.resolve == nil || a.check == nil {
		return false
	}
	if a.previewOnly {
		return a.admit == nil && a.matches == nil
	}
	return a.admit != nil && a.matches != nil
}

var previewAdapters = map[contract.Ref]previewAdapter{
	capability.HTTPTaskRef: {
		tools:    map[string]common.Tool{capability.HTTPTaskAdapter: common.ToolHTTPTask},
		executor: capability.HTTPTaskExecutor,
		resolve:  taskMaterial, check: taskTarget,
		admit: httpAdmission, matches: taskMatches,
	},
	recordingRef: {
		tools:    map[string]common.Tool{capability.MitmdumpImplementation: common.ToolMitmdump},
		executor: capability.NativeExecutor, restoreLimits: restoreRecordingLimits,
		resolve: recordMaterial, check: httpTarget,
		admit: httpAdmission, matches: recordMatches,
	},
	replayRef: {
		tools:    map[string]common.Tool{capability.MitmdumpReplayImplementation: common.ToolMitmdump},
		executor: capability.NativeExecutor,
		resolve:  replayMaterial, check: replayTarget,
		admit: httpAdmission, matches: replayMatches,
	},
	capability.HTTPLoadRef: {
		tools:    map[string]common.Tool{capability.K6Implementation: common.ToolK6},
		executor: capability.NativeExecutor,
		resolve:  loadMaterial, check: loadTarget,
		admit: loadAdmission, matches: loadMatches,
	},
	capability.NetworkLatencyRef: {
		tools:    map[string]common.Tool{capability.ToxiproxyImplementation: common.ToolToxiproxy},
		executor: capability.ProxyExecutor,
		resolve:  latencyMaterial, check: latencyTarget, ownsDependencies: true,
		admit: latencyAdmission, matches: latencyMatches,
	},
	capability.GeneratorRef: {
		tools:    map[string]common.Tool{capability.GeneratorImplementation: common.ToolPython},
		executor: capability.NativeExecutor,
		resolve:  generatorMaterial, check: dataTarget,
		admit: dataAdmission, matches: generatorMatches,
	},
	capability.ComparisonRef: {
		tools:    map[string]common.Tool{capability.ComparisonImplementation: common.ToolDuckDB},
		executor: capability.NativeExecutor,
		resolve:  comparisonMaterial, check: comparisonTarget,
		admit: dataAdmission, matches: comparisonMatches,
	},
}

func (d recordingDeployment) adapterFor(ref contract.Ref) (previewAdapter, bool) {
	if a, ok := previewAdapters[ref]; ok {
		return a, true
	}
	if recordingContract(d.directory, ref) {
		return previewAdapters[recordingRef], true
	}
	if replayContract(d.directory, ref) {
		return previewAdapters[replayRef], true
	}
	return previewAdapter{}, false
}

func httpAdmission(*catalog.Catalog, config.PreviewSettings, planner.Execution, planner.ExecutionStep) bool {
	return true
}

func loadAdmission(_ *catalog.Catalog, settings config.PreviewSettings, e planner.Execution, s planner.ExecutionStep) bool {
	if settings.Load == nil || settings.Load.Execution == nil || s.StopAfter != nil || e.ModelBudget != nil {
		return false
	}
	if len(e.Steps) == 1 {
		return len(s.Dependencies) == 0
	}
	if _, ok := s.Inputs["dataset"]; ok {
		// checkSampleChain has already validated the connected producers.
		return true
	}
	// The latency adapter verifies the exact route, source and active window.
	load := capability.InterventionLoad(e.Steps)
	return load != nil && load.ID == s.ID
}

func latencyAdmission(_ *catalog.Catalog, settings config.PreviewSettings, e planner.Execution, fault planner.ExecutionStep) bool {
	if settings.Load == nil || settings.Load.Execution == nil || e.Reset != nil || fault.StopAfter != nil || len(fault.Inputs) != 0 {
		return false
	}
	for _, route := range settings.LatencyTargets {
		if route.Control != nil && targetIdentity(route.Registration) == fault.Target {
			return (latencyDeployment{route.ID: route}).checkLatencyPair(e, fault) == nil
		}
	}
	return false
}

func latencyMatches(step planner.ExecutionStep, current planner.StepMaterial) bool {
	var frozen, live capability.LatencyIntent
	var cleanup capability.ProxyRoute
	return maps.Equal(step.Limits, current.Limits) && json.Unmarshal(step.Intent, &frozen) == nil &&
		json.Unmarshal(current.Intent, &live) == nil && frozen == live &&
		json.Unmarshal(step.Cleanup, &cleanup) == nil && cleanup == live.Route
}

func dataAdmission(_ *catalog.Catalog, settings config.PreviewSettings, _ planner.Execution, _ planner.ExecutionStep) bool {
	return settings.Comparison != nil && settings.Comparison.Execution != nil
}

func targetError(s planner.ExecutionStep, msg string) error {
	return &planner.RelationshipError{Step: s.ID, Field: "target", Detail: msg}
}

func httpTarget(d recordingDeployment, _ context.Context, e planner.Execution, s planner.ExecutionStep) error {
	if t, ok := d.targets[s.Target.ResourceID]; !ok || t.ProjectID != e.ProjectID {
		return targetError(s, "target is not registered for this project")
	}
	return nil
}

func replayTarget(d recordingDeployment, ctx context.Context, e planner.Execution, s planner.ExecutionStep) error {
	if err := httpTarget(d, ctx, e, s); err != nil {
		return err
	}
	if _, scoped := s.Inputs["scope"]; scoped {
		if err := d.checkDatasetInputs(ctx, e, s, "scope"); err != nil {
			return err
		}
	}
	return d.checkReplaySample(ctx, e, s)
}

func latencyTarget(d recordingDeployment, _ context.Context, e planner.Execution, s planner.ExecutionStep) error {
	return d.latency.checkLatencyPair(e, s)
}

func dataTarget(d recordingDeployment, ctx context.Context, e planner.Execution, s planner.ExecutionStep) error {
	if d.comparison == nil || d.comparison.targets[s.Target.ResourceID].ProjectID != e.ProjectID {
		return targetError(s, "comparison workspace is not registered for this project")
	}
	if _, ok := s.Inputs["dataset"]; ok {
		return d.checkDatasetInputs(ctx, e, s, "dataset")
	}
	return nil
}

func comparisonTarget(d recordingDeployment, ctx context.Context, e planner.Execution, s planner.ExecutionStep) error {
	if err := dataTarget(d, ctx, e, s); err != nil {
		return err
	}
	return d.checkDatasetInputs(ctx, e, s, "left", "right")
}

func loadMaterial(d recordingDeployment, ctx context.Context, step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	m, err := d.load.resolve(step, provider)
	if err != nil || len(step.Inputs) == 1 {
		return m, err
	}
	var i capability.HTTPLoadIntent
	if err = json.Unmarshal(m.Intent, &i); err != nil {
		return m, err
	}
	return m, d.checkProjectFiles(ctx, d.load.targets[step.Target].ProjectID, ".js", m, i.Script, i.Template, i.MatchesTemplate)
}

func latencyMaterial(d recordingDeployment, ctx context.Context, step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	return d.latency.resolve(step, provider)
}

func comparisonMaterial(d recordingDeployment, ctx context.Context, step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	return d.comparison.resolve(step, provider)
}

func generatorMaterial(d recordingDeployment, ctx context.Context, step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	m, err := d.comparison.resolveGenerator(step, provider)
	if err != nil || len(step.Inputs) == 0 {
		return m, err
	}
	i, err := capability.ReadGeneratorIntent(m.Intent)
	if err != nil {
		return m, err
	}
	return m, d.checkProjectFiles(ctx, d.comparison.targets[step.Target].ProjectID, ".py", m, i.Script, i.Template, i.MatchesTemplate)
}

func loadMatches(step planner.ExecutionStep, current planner.StepMaterial) bool {
	var frozen, live capability.HTTPLoadIntent
	return step.Resources != nil && current.Resources != nil && *step.Resources == *current.Resources &&
		maps.Equal(step.Limits, current.Limits) && json.Unmarshal(step.Intent, &frozen) == nil &&
		json.Unmarshal(current.Intent, &live) == nil && frozen == live
}

func replayMatches(step planner.ExecutionStep, current planner.StepMaterial) bool {
	var oldIntent, newIntent capability.HTTPReplayIntent
	if json.Unmarshal(step.Intent, &oldIntent) != nil || json.Unmarshal(current.Intent, &newIntent) != nil {
		return false
	}
	oldSample, newSample := oldIntent.Sample, newIntent.Sample
	oldIntent.Sample, newIntent.Sample = nil, nil
	sameSample := oldSample == nil && newSample == nil || oldSample != nil && newSample != nil && *oldSample == *newSample
	return sameSample && oldIntent == newIntent && maps.Equal(step.Limits, current.Limits)
}

func generatorMatches(step planner.ExecutionStep, current planner.StepMaterial) bool {
	old, e1 := capability.ReadGeneratorIntent(step.Intent)
	now, e2 := capability.ReadGeneratorIntent(current.Intent)
	return e1 == nil && e2 == nil && old == now
}

func comparisonMatches(step planner.ExecutionStep, current planner.StepMaterial) bool {
	return maps.Equal(step.Limits, current.Limits) && matchesComparisonIntent(step.Intent, current.Intent)
}

// Rebuild with the original limit when the deployment ceiling has increased.
// A tighter current ceiling must still fail the exact material comparison.
func restoreRecordingLimits(d *recordingDeployment, step planner.ExecutionStep) {
	if n := step.Limits["max_bytes"]; n > 0 && n < d.maxBytes {
		d.maxBytes = n
	}
}

func recordMatches(step planner.ExecutionStep, current planner.StepMaterial) bool {
	var oldIntent, newIntent capability.HTTPRecordingIntent
	return step.AdapterContract == (contract.Ref{ID: capability.HTTPRecordAdapter, Version: "v1"}) && len(step.Inputs) == 0 &&
		json.Unmarshal(step.Intent, &oldIntent) == nil && json.Unmarshal(current.Intent, &newIntent) == nil &&
		oldIntent.Endpoint == newIntent.Endpoint && oldIntent.DurationSeconds == newIntent.DurationSeconds &&
		oldIntent.MaxBytes > 0 && oldIntent.MaxBytes == newIntent.MaxBytes &&
		maps.Equal(step.Limits, current.Limits) && maps.Equal(step.Limits, map[string]int64{"max_bytes": oldIntent.MaxBytes})
}
