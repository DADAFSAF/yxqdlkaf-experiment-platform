// Package bootstrap assembles production catalog and planner dependencies.
package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"strings"
	"time"

	catalogfiles "github.com/DADAFSAF/yxqdlkaf-experiment-platform/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python/mitmdump"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// DefaultRecordingBudgetMS allows the maximum capture duration plus local end processing.
const DefaultRecordingBudgetMS = int64(315_000)

const processEndBudgetMS = int64(15_000)

// LoadCatalog opens the embedded versioned declarations used by preview and discovery.
func LoadCatalog() (*catalog.Catalog, error) {
	return catalog.Load(catalogfiles.Declarations, catalog.Registry{
		Adapters:  []string{capability.HTTPRecordAdapter, capability.HTTPReplayAdapter, capability.HarnessAdapter, capability.HTTPLoadAdapter, capability.LatencyAdapter, capability.ComparisonAdapter, capability.GeneratorImplementation, contract.MiddlewareProvider},
		Providers: []string{capability.MitmdumpImplementation, capability.MitmdumpReplayImplementation, capability.HarnessProvider, capability.K6Implementation, capability.ToxiproxyImplementation, capability.ComparisonImplementation, capability.GeneratorImplementation, contract.MiddlewareProvider},
		Executors: []string{capability.NativeExecutor, capability.HarnessExecutor, capability.ProxyExecutor, "infra-http"},
		DataTypes: []contract.Ref{capability.ComparisonInputRef, capability.ComparisonResultRef, {ID: "http-capture", Version: "v1"}, {ID: "http-replay-result", Version: "v1"},
			{ID: "load-dataset", Version: "v1"}, {ID: "load-summary", Version: "v1"}, {ID: "load-window", Version: "v1"}},
	})
}

type recordingDeployment struct {
	middleware map[string]MiddlewareRoute
	comparison *comparisonDeployment
	pools      map[string]planner.StartCapacity
	location   planner.TargetIdentity
	targets    map[string]config.HTTPTarget
	digest     string
	maxBytes   int64
	samples    ReplaySampleCatalog
	harness    *harnessDeployment
	load       *loadDeployment
	latency    latencyDeployment
}

// RecordingPreview prepares registered traffic and Harness intents against
// operator-maintained deployment identities. It performs no target operation.
func RecordingPreview(directory *catalog.Catalog, reader planner.ScenarioReader, freezer planner.Freezer, config config.PreviewSettings, samples ReplaySampleCatalog) (planner.PreviewService, error) {
	deployed, err := validateRecordingDeployment(config)
	if err != nil {
		return planner.PreviewService{}, err
	}
	deployed.samples = samples
	return planner.PreviewService{
		Scenarios: reader, Catalog: directory, Freezer: freezer,
		Policies: map[contract.Ref]planner.ParameterPolicy{
			capability.NetworkLatencyRef:                 {AllowOverride: map[string]bool{"durationSeconds": true, "latencyMs": true}},
			capability.HTTPLoadRef:                       {AllowOverride: map[string]bool{"durationSeconds": true, "iterationsPerSecond": true, "maxVUs": true}},
			{ID: capability.HTTPRecordID, Version: "v1"}: {AllowOverride: map[string]bool{"durationSeconds": true}},
			{ID: capability.HTTPReplayID, Version: "v1"}: {AllowOverride: map[string]bool{"maxEntries": true, "timeoutSeconds": true}},
			capability.HarnessTaskRef:                    {AllowOverride: map[string]bool{"input": true, "timeoutSeconds": true}},
		},
		ResolveCandidate: deployed.resolve, CheckExecution: deployed.checkExecution, ResolveReset: deployed.resolveReset,
	}, nil
}

func validateRecordingDeployment(settings config.PreviewSettings) (recordingDeployment, error) {
	localSlots, _, _, err := settings.ProcessSlots.Limits()
	if err != nil {
		return recordingDeployment{}, err
	}
	pools := map[string]planner.StartCapacity{capability.NativeExecutor: {Pool: "local-process", Slots: localSlots, UntilExit: true}}
	if settings.Harness != nil {
		httpSlots, _, _, err := settings.Harness.HTTPSlots.Limits()
		if err != nil {
			return recordingDeployment{}, err
		}
		pools[capability.HarnessExecutor] = planner.StartCapacity{Pool: "harness-http", Slots: httpSlots}
	}
	routes, err := middlewareRoutes(settings.Middleware)
	if err != nil {
		return recordingDeployment{}, err
	}
	if len(routes) > 0 {
		pools["infra-http"] = planner.StartCapacity{Pool: "infra-http", Slots: 1}
	}
	harness, err := configuredHarness(settings.Harness)
	if err != nil {
		return recordingDeployment{}, err
	}
	load, err := configuredLoad(settings.Location, settings.Load)
	if err != nil {
		return recordingDeployment{}, err
	}
	latency, err := configuredLatency(settings.LatencyTargets, load)
	if err != nil {
		return recordingDeployment{}, err
	}
	if len(latency) > 0 {
		pools[capability.ProxyExecutor] = planner.StartCapacity{Pool: "proxy-http", Slots: 1}
	}
	comparison, err := configuredComparison(settings.Location, settings.Comparison)
	if err != nil {
		return recordingDeployment{}, err
	}
	if (len(routes) > 0 || harness != nil || load != nil || comparison != nil) && len(settings.Targets) == 0 && settings.RecordingToolSHA256 == "" {
		return recordingDeployment{middleware: routes, comparison: comparison, harness: harness, load: load, latency: latency, pools: pools}, nil
	}
	local := targetIdentity(settings.Location)
	toolHash, err := hex.DecodeString(settings.RecordingToolSHA256)
	if err != nil || len(toolHash) != sha256.Size || strings.ToLower(settings.RecordingToolSHA256) != settings.RecordingToolSHA256 ||
		!validRegistration(settings.Location) || len(settings.Targets) == 0 {
		return recordingDeployment{}, errors.New("preview deployment requires location, registered targets and lowercase tool SHA-256")
	}
	maxBytes := settings.RecordingMaxBytes
	if maxBytes == 0 {
		maxBytes = capability.HTTPRecordMaxBytes
	}
	if maxBytes < 1 || maxBytes > capability.HTTPRecordMaxBytes {
		return recordingDeployment{}, errors.New("invalid deployed recording byte limit")
	}
	targets := make(map[string]config.HTTPTarget, len(settings.Targets))
	for _, target := range settings.Targets {
		if target.RecordingReadiness != "" && target.RecordingReadiness != contract.CaptureOpenV1 {
			return recordingDeployment{}, errors.New("unknown recording readiness condition")
		}
		endpoint, err := url.Parse(target.URL)
		if !validRegistration(target.Registration) || strings.TrimSpace(target.ProjectID) == "" || err != nil ||
			(endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Hostname() == "" || endpoint.User != nil ||
			endpoint.RawQuery != "" || endpoint.Fragment != "" {
			return recordingDeployment{}, errors.New("invalid registered HTTP recording target")
		}
		if _, exists := targets[target.ID]; exists {
			return recordingDeployment{}, errors.New("duplicate registered HTTP target ID")
		}
		target.URL = endpoint.String()
		targets[target.ID] = target
	}
	return recordingDeployment{middleware: routes, comparison: comparison, pools: pools, location: local, targets: targets, digest: settings.RecordingToolSHA256, maxBytes: maxBytes, harness: harness, load: load, latency: latency}, nil
}

func (d recordingDeployment) resolve(ctx context.Context, step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	if err := ctx.Err(); err != nil {
		return planner.StepMaterial{}, err
	}
	if isMiddleware(step.Capability) {
		return d.middleware[step.Target].material(step, provider)
	}
	if step.Capability == capability.HarnessTaskRef {
		return d.harness.resolve(step, provider)
	}
	if step.Capability == capability.HTTPLoadRef {
		return d.load.resolve(step, provider)
	}
	if step.Capability == capability.NetworkLatencyRef {
		return d.latency.resolve(step, provider)
	}
	if step.Capability == capability.ComparisonRef {
		return d.comparison.resolve(step, provider)
	}
	if step.Capability == capability.GeneratorRef {
		return d.comparison.resolveGenerator(step, provider)
	}

	target, exists := d.targets[step.Target]
	if !exists {
		return planner.StepMaterial{}, errors.New("target does not resolve to a registered HTTP endpoint")
	}
	if step.Capability == (contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}) {
		return d.resolveReplay(step, provider, target)
	}
	if provider.Spec.Implementation != capability.MitmdumpImplementation || provider.Spec.Executor != capability.NativeExecutor {
		return planner.StepMaterial{}, errors.New("recording requires the registered mitmdump process binding")
	}
	draft, err := capability.BuildHTTPRecording(step, target.URL, d.maxBytes)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	body, err := json.Marshal(draft)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	providerImplementation := contract.Ref{ID: provider.Spec.Implementation, Version: "v1"}
	executorImplementation := contract.Ref{ID: provider.Spec.Executor, Version: "v1"}
	_, addonDigest, err := mitmdump.Recorder()
	if err != nil {
		return planner.StepMaterial{}, err
	}
	contractSHA, err := bindingDigest(providerImplementation, executorImplementation, provider, d.digest, addonDigest)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	return planner.StepMaterial{
		AdapterContract: contract.Ref{ID: capability.HTTPRecordAdapter, Version: "v1"},
		Limits:          map[string]int64{"max_bytes": draft.MaxBytes},
		Target:          targetIdentity(target.Registration),
		Binding: planner.ExecutionBinding{Readiness: target.RecordingReadiness, Provider: provider.Metadata, ProviderImplementation: providerImplementation,
			ExecutorImplementation: executorImplementation, ContractDigest: contractSHA, ExecutionMode: "process",
			Location: d.location, ToolArtifactSHA256: d.digest, SupportArtifactSHA256: addonDigest},
		BudgetMS: draft.DurationSeconds*time.Second.Milliseconds() + processEndBudgetMS,
		Outputs:  map[string]planner.Output{"capture": {Availability: planner.AfterExit, RequiredForSuccess: true}},
		Intent:   body,
	}, nil
}

func (d recordingDeployment) checkExecution(ctx context.Context, execution planner.Execution) error {
	if err := planner.CheckStartCapacity(execution.Steps, d.pools); err != nil {
		return err
	}
	if err := execution.ValidateModelBudget(); err != nil {
		return err
	}
	liveSources := make(map[string]bool)
	readySources := make(map[string]bool)
	for _, s := range execution.Steps {
		liveSources[s.ID] = s.Capability == capability.HarnessTaskRef && s.Binding.Readiness == contract.HarnessLiveV1 ||
			s.Capability.ID == capability.HTTPRecordID && s.Binding.Readiness == contract.CaptureOpenV1
		readySources[s.ID] = liveSources[s.ID] || s.Capability == capability.HarnessTaskRef && s.Binding.Readiness == contract.HarnessRunningV1
	}
	for _, step := range execution.Steps {
		if isMiddleware(step.Capability) {
			if err := d.middleware[step.Target.ResourceID].validatePair(execution, step); err != nil {
				return err
			}
		}
		if step.BudgetMS > execution.BudgetMS {
			return &planner.RelationshipError{Step: step.ID, Field: "budget_ms", Detail: "execution and end processing exceed the batch budget"}
		}
		if isMiddleware(step.Capability) {
			continue
		}
		if step.Capability == capability.NetworkLatencyRef {
			if err := d.latency.checkLatencyPair(execution, step); err != nil {
				return err
			}
			continue
		}
		if step.Capability == capability.HarnessTaskRef {
			if d.harness == nil || d.harness.targets[step.Target.ResourceID].ProjectID != execution.ProjectID {
				return &planner.RelationshipError{Step: step.ID, Field: "target", Detail: "Harness profile is not registered for this project"}
			}
		} else if step.Capability == capability.HTTPLoadRef {
			if d.load == nil || d.load.targets[step.Target.ResourceID].ProjectID != execution.ProjectID {
				return &planner.RelationshipError{Step: step.ID, Field: "target", Detail: "load target is not registered for this project"}
			}
		} else if step.Capability == capability.ComparisonRef || step.Capability == capability.GeneratorRef {
			if d.comparison == nil || d.comparison.targets[step.Target.ResourceID].ProjectID != execution.ProjectID {
				return &planner.RelationshipError{Step: step.ID, Field: "target", Detail: "comparison workspace is not registered for this project"}
			}
			if step.Capability == capability.ComparisonRef {
				if err := d.checkComparisonInputs(ctx, execution, step); err != nil {
					return err
				}
			}
		} else if d.targets[step.Target.ResourceID].ProjectID != execution.ProjectID {
			return &planner.RelationshipError{Step: step.ID, Field: "target", Detail: "target is not registered for this project"}
		}
		if step.StopAfter != nil && !supportsCaptureStop(execution, step) {
			return &planner.RelationshipError{Step: step.ID, Field: "stop_after", Detail: "selected binding has no normal stop operation that confirms completion and output delivery"}
		}
		hasLive := false
		for _, dep := range step.Dependencies {
			if dep.Gate == scenario.WhileRunning {
				if hasLive {
					return &planner.RelationshipError{Step: step.ID, Field: "dependencies", Detail: "duplicate sustained dependency"}
				}
				hasLive = true
			}
			if dep.Gate == scenario.WhileRunning && (!liveSources[dep.Step] ||
				step.Capability != capability.HarnessTaskRef || len(execution.Steps) != 2 || execution.ModelBudget != nil) {
				return &planner.RelationshipError{Step: step.ID, Field: "dependencies", Detail: "binding exposes no ready evidence or unsupported overlap (requires harness_live_v1 or capture_open_v1 followed by one Harness step without model budget): " + dep.Step}
			}
			if dep.Gate == scenario.WhenReady && !readySources[dep.Step] {
				return &planner.RelationshipError{Step: step.ID, Field: "dependencies", Detail: "missing readiness condition on predecessor " + dep.Step}
			}
		}
		if step.Capability.ID == capability.HTTPReplayID {
			if err := d.checkReplaySample(ctx, execution, step); err != nil {
				return err
			}
		}
	}
	return nil
}

func bindingDigest(provider, executor contract.Ref, declaration contract.Provider, tool, addon string) (string, error) {
	body, err := json.Marshal(struct {
		Provider, Executor contract.Ref
		ProviderRef        contract.Ref
		Operations         []contract.Action
		ToolDigest         string
		AddonDigest        string
	}{provider, executor, declaration.Metadata, declaration.Spec.Operations, tool, addon})
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(body)
	return hex.EncodeToString(hash[:]), nil
}

func validRegistration(value config.Registration) bool {
	return strings.TrimSpace(value.Authority) != "" && strings.TrimSpace(value.ID) != "" && strings.TrimSpace(value.Revision) != ""
}

func targetIdentity(value config.Registration) planner.TargetIdentity {
	return planner.TargetIdentity{Authority: value.Authority, ResourceID: value.ID, Revision: value.Revision}
}

// RecordingBinding returns the exact Provider key used by recording execution.
func RecordingBinding(directory *catalog.Catalog, settings config.PreviewSettings) (dispatch.Binding, error) {
	return trafficBinding(directory, settings, capability.MitmdumpImplementation, mitmdump.Recorder)
}

// ReplayBinding returns the exact Provider key for replay execution.
func ReplayBinding(directory *catalog.Catalog, settings config.PreviewSettings) (dispatch.Binding, error) {
	return trafficBinding(directory, settings, capability.MitmdumpReplayImplementation, mitmdump.Replay)
}

func trafficBinding(directory *catalog.Catalog, settings config.PreviewSettings, implementation string, source func() ([]byte, string, error)) (dispatch.Binding, error) {
	ref := contract.Ref{ID: implementation, Version: "v1"}
	declaration, ok := directory.Provider(ref)
	if !ok {
		return dispatch.Binding{}, errors.New("recording provider declaration missing")
	}
	_, addon, err := source()
	if err != nil {
		return dispatch.Binding{}, err
	}
	return processBinding(declaration, settings.RecordingToolSHA256, addon)
}

// LoadBinding uses the same script and executable digests as preview.
func LoadBinding(directory *catalog.Catalog, tool, script string) (dispatch.Binding, error) {
	declaration, ok := directory.Provider(contract.Ref{ID: capability.K6Implementation, Version: "v1"})
	if !ok {
		return dispatch.Binding{}, errors.New("k6 provider declaration missing")
	}
	return processBinding(declaration, tool, script)
}

func processBinding(declaration contract.Provider, tool, script string) (dispatch.Binding, error) {
	provider := contract.Ref{ID: declaration.Spec.Implementation, Version: "v1"}
	executor := contract.Ref{ID: declaration.Spec.Executor, Version: "v1"}
	digest, err := bindingDigest(provider, executor, declaration, tool, script)
	return dispatch.Binding{Provider: provider, Executor: executor, Digest: digest}, err
}

// ValidateTrafficPlan checks the frozen steps and their target and input scope.
func ValidateTrafficPlan(ctx context.Context, directory *catalog.Catalog, settings config.PreviewSettings, samples ReplaySampleCatalog, plan planner.Snapshot) error {
	if plan.Execution.Reset != nil {
		// Never run the pressure phase while its requested reset cannot be executed.
		return runtime.ErrUnsupportedPlan
	}
	deployed, err := validateRecordingDeployment(settings)
	if err != nil {
		return err
	}
	deployed.samples = samples
	for _, step := range plan.Execution.Steps {
		// Preview alone cannot authorize deployment or a live-load intervention.
		if isMiddleware(step.Capability) {
			route := deployed.middleware[step.Target.ResourceID]
			if !settings.MiddlewareExecution || route.validatePair(plan.Execution, step) != nil {
				return runtime.ErrUnsupportedPlan
			}
			pair, e := route.Steps()
			if e != nil {
				return runtime.ErrUnsupportedPlan
			}
			expected := plan.Execution
			expected.Steps = pair
			digest, e := planner.ExecutionDigest(expected)
			if e != nil || digest != plan.Digest {
				return runtime.ErrUnsupportedPlan
			}
			if _, e = planner.FrozenProvider(directory, step); e != nil {
				return errors.Join(runtime.ErrUnsupportedPlan, e)
			}
			continue
		}
		if step.Capability == capability.NetworkLatencyRef {
			return runtime.ErrUnsupportedPlan
		}
		if step.Capability == capability.HTTPLoadRef && (settings.Load == nil || settings.Load.Execution == nil ||
			len(plan.Execution.Steps) != 1 || len(step.Dependencies) != 0 || step.StopAfter != nil || plan.Execution.ModelBudget != nil) {
			return runtime.ErrUnsupportedPlan
		}
		if step.Capability == capability.ComparisonRef && (settings.Comparison == nil || settings.Comparison.Execution == nil ||
			!supportedComparisonBatch(plan.Execution)) {
			return runtime.ErrUnsupportedPlan
		}
		if step.Capability == capability.GeneratorRef && (settings.Comparison == nil || settings.Comparison.Execution == nil || !supportedComparisonBatch(plan.Execution)) {
			return runtime.ErrUnsupportedPlan
		}
		declaration, err := planner.FrozenProvider(directory, step)
		if err != nil {
			return errors.Join(runtime.ErrUnsupportedPlan, err)
		}
		current, err := deployed.frozenMaterial(ctx, declaration, step)
		if err != nil {
			var field *scenario.FieldError
			if errors.As(err, &field) {
				return errors.Join(runtime.ErrUnsupportedPlan, &planner.RelationshipError{Step: step.ID, Field: field.Field, Detail: field.Detail})
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if err != nil || !matchesTrafficBinding(step, current, plan.Execution.ModelBudget == nil) {
			return errors.Join(runtime.ErrUnsupportedPlan, &planner.RelationshipError{Step: step.ID, Field: "binding", Detail: "original execution binding no longer matches the deployment"})
		}
	}
	if err := deployed.checkExecution(ctx, plan.Execution); err != nil {
		var invalid *planner.RelationshipError
		if errors.As(err, &invalid) {
			return errors.Join(runtime.ErrUnsupportedPlan, invalid)
		}
		return err
	}
	return nil
}

func (d recordingDeployment) frozenMaterial(ctx context.Context, declaration contract.Provider, step planner.ExecutionStep) (planner.StepMaterial, error) {
	values := make(map[string]json.RawMessage, len(step.Parameters))
	for name, value := range step.Parameters {
		values[name] = value.Value
	}
	return d.resolve(ctx, scenario.Step{ID: step.ID, Capability: step.Capability, Target: step.Target.ResourceID,
		Parameters: values, Inputs: step.Inputs}, declaration)
}
func matchesTrafficBinding(step planner.ExecutionStep, current planner.StepMaterial, legacyBudget bool) bool {
	if step.AdapterContract != current.AdapterContract || step.Target != current.Target || !sameExecutionBinding(step.Binding, current.Binding) ||
		step.BudgetMS != current.BudgetMS || !maps.Equal(step.Outputs, current.Outputs) || len(step.Cleanup) != 0 {
		return false
	}
	if step.Capability == capability.HTTPLoadRef {
		var frozen, live capability.HTTPLoadIntent
		return step.Resources != nil && current.Resources != nil && *step.Resources == *current.Resources &&
			maps.Equal(step.Limits, current.Limits) && json.Unmarshal(step.Intent, &frozen) == nil &&
			json.Unmarshal(current.Intent, &live) == nil && frozen == live
	}
	if step.Capability == capability.HarnessTaskRef {
		// Older plans record the entire budget in the intent alone.
		return sameHarnessIntent(step.Intent, current.Intent) && (legacyBudget && len(step.Limits) == 0 || maps.Equal(step.Limits, current.Limits))
	}
	if step.Capability == (contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}) {
		var oldIntent, newIntent capability.HTTPReplayIntent
		if json.Unmarshal(step.Intent, &oldIntent) != nil || json.Unmarshal(current.Intent, &newIntent) != nil {
			return false
		}
		oldSample, newSample := oldIntent.Sample, newIntent.Sample
		oldIntent.Sample, newIntent.Sample = nil, nil
		sameSample := oldSample == nil && newSample == nil || oldSample != nil && newSample != nil && *oldSample == *newSample
		return sameSample && oldIntent == newIntent && maps.Equal(step.Limits, current.Limits)
	}
	if step.Capability == capability.GeneratorRef {
		old, e1 := capability.ReadGeneratorIntent(step.Intent)
		now, e2 := capability.ReadGeneratorIntent(current.Intent)
		return e1 == nil && e2 == nil && old == now
	}
	if step.Capability == capability.ComparisonRef {
		return maps.Equal(step.Limits, current.Limits) && matchesComparisonIntent(step.Intent, current.Intent)
	}
	var oldIntent, newIntent capability.HTTPRecordingIntent
	return step.Capability == (contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}) && len(step.Inputs) == 0 &&
		json.Unmarshal(step.Intent, &oldIntent) == nil && json.Unmarshal(current.Intent, &newIntent) == nil &&
		oldIntent.Endpoint == newIntent.Endpoint && oldIntent.DurationSeconds == newIntent.DurationSeconds &&
		oldIntent.MaxBytes > 0 && oldIntent.MaxBytes <= newIntent.MaxBytes &&
		maps.Equal(step.Limits, map[string]int64{"max_bytes": oldIntent.MaxBytes})
}

func supportsCaptureStop(plan planner.Execution, parent planner.ExecutionStep) bool {
	stop := parent.StopAfter
	if parent.Capability.ID != capability.HTTPRecordID || parent.Binding.Readiness != contract.CaptureOpenV1 || len(plan.Steps) != 2 || plan.ModelBudget != nil || stop == nil || (stop.Gate != scenario.AfterSuccess && stop.Gate != scenario.AfterTerminal) {
		return false
	}
	for _, s := range plan.Steps {
		if s.ID != stop.Step || s.Capability != capability.HarnessTaskRef {
			continue
		}
		for _, dep := range s.Dependencies {
			if dep.Step == parent.ID && dep.Gate == scenario.WhileRunning {
				return true
			}
		}
	}
	return false
}
