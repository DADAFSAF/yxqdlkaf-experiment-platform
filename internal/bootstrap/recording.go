// Package bootstrap assembles production catalog and planner dependencies.
package bootstrap

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	catalogfiles "github.com/DADAFSAF/yxqdlkaf-experiment-platform/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python/mitmdump"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// DefaultRecordingBudgetMS allows the maximum capture duration plus local end processing.
const DefaultRecordingBudgetMS = int64(315_000)

const processEndBudgetMS = int64(15_000)

// LoadCatalog opens the embedded versioned declarations used by preview and discovery.
func LoadCatalog() (*catalog.Catalog, error) {
	directory, _, err := LoadExecutionCatalog()
	return directory, err
}

// LoadDeclarationCatalog reads discovery metadata without compiling Runtime policies.
func LoadDeclarationCatalog() (*catalog.Catalog, error) {
	return catalog.Load(catalogfiles.Declarations, executionRegistry())
}

// LoadExecutionCatalog validates and compiles a single catalog snapshot for
// both the Linux submission service and startup reconciliation.
func LoadExecutionCatalog() (*catalog.Catalog, runtime.StepPolicies, error) {
	directory, err := LoadDeclarationCatalog()
	if err != nil {
		return nil, runtime.StepPolicies{}, err
	}
	policies, err := ExecutionPolicies(directory)
	if err != nil {
		return nil, runtime.StepPolicies{}, err
	}
	return directory, policies, nil
}

func executionRegistry() catalog.Registry {
	return catalog.Registry{
		Adapters:  []string{capability.HTTPTaskAdapter, capability.HTTPRecordAdapter, capability.HTTPReplayAdapter, capability.HTTPLoadAdapter, capability.LatencyAdapter, capability.ComparisonAdapter, capability.GeneratorImplementation},
		Providers: registeredImplementations(),
		Executors: []string{capability.HTTPTaskExecutor, capability.NativeExecutor, capability.ProxyExecutor},
		DataTypes: []contract.Ref{capability.ProjectScriptRef, capability.ParameterTemplateRef, capability.ComparisonInputRef, capability.ComparisonResultRef, {ID: "http-capture", Version: "v1"}, {ID: "http-replay-result", Version: "v1"},
			{ID: "load-dataset", Version: "v1"}, {ID: "load-summary", Version: "v1"}, {ID: "load-window", Version: "v1"}},
	}
}

type recordingDeployment struct {
	tasks      map[string]config.HTTPTask
	comparison *comparisonDeployment
	pools      map[string]planner.StartCapacity
	location   planner.TargetIdentity
	targets    map[string]config.HTTPTarget
	digest     string
	maxBytes   int64
	samples    ReplaySampleCatalog
	directory  *catalog.Catalog

	load    *loadDeployment
	latency latencyDeployment
}

// RecordingPreview prepares registered capability intents against
// operator-maintained deployment identities. It performs no target operation.
func RecordingPreview(directory *catalog.Catalog, reader planner.ScenarioReader, freezer planner.Freezer, config config.PreviewSettings, samples ReplaySampleCatalog) (planner.PreviewService, error) {
	deployed, err := validateRecordingDeployment(config)
	if err != nil {
		return planner.PreviewService{}, err
	}
	deployed.samples = samples
	deployed.directory = directory
	return planner.PreviewService{
		Scenarios: reader, Catalog: directory, Freezer: freezer, InitialRule: evaluation.InitialRuleV1,
		ResolveCandidate: deployed.resolve, CheckExecution: deployed.checkExecution, ResolveReset: deployed.resolveReset,
	}, nil
}

func validateRecordingDeployment(settings config.PreviewSettings) (recordingDeployment, error) {
	localSlots, _, _, err := settings.ProcessSlots.Limits()
	if err != nil {
		return recordingDeployment{}, err
	}
	pools := map[string]planner.StartCapacity{capability.NativeExecutor: {Pool: "local-process", Slots: localSlots, UntilExit: true}}
	if settings.Harness != nil || len(settings.Middleware) != 0 || settings.MiddlewareExecution {
		return recordingDeployment{}, errors.New("retired execution bindings are not accepted")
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
	tasks := map[string]config.HTTPTask{}
	for _, t := range settings.HTTPTasks {
		if _, dup := tasks[t.ID]; dup || !validTask(t) {
			return recordingDeployment{}, errors.New("invalid or duplicate HTTP task mapping")
		}
		tasks[t.ID] = t
		pools[capability.HTTPTaskExecutor] = planner.StartCapacity{Pool: "task-http", Slots: 1}
	}
	if (len(tasks) > 0 || load != nil || comparison != nil) && len(settings.Targets) == 0 && settings.RecordingToolSHA256 == "" {
		return recordingDeployment{tasks: tasks, comparison: comparison, load: load, latency: latency, pools: pools}, nil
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
		endpoint := contract.ParseHTTPEndpoint(target.URL)
		if !validRegistration(target.Registration) || strings.TrimSpace(target.ProjectID) == "" || endpoint == nil {
			return recordingDeployment{}, errors.New("invalid registered HTTP recording target")
		}
		if _, exists := targets[target.ID]; exists {
			return recordingDeployment{}, errors.New("duplicate registered HTTP target ID")
		}
		target.URL = endpoint.String()
		targets[target.ID] = target
	}
	return recordingDeployment{tasks: tasks, comparison: comparison, pools: pools, location: local, targets: targets, digest: settings.RecordingToolSHA256, maxBytes: maxBytes, load: load, latency: latency}, nil
}

func (d recordingDeployment) resolve(ctx context.Context, step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	if err := ctx.Err(); err != nil {
		return planner.StepMaterial{}, err
	}

	adapter, ok := d.adapterFor(step.Capability)
	if !ok {
		return planner.StepMaterial{}, errors.New("unregistered capability contract")
	}
	if !adapter.supports(provider) {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "provider", Detail: "unsupported tool or execution engine for this capability"}
	}
	return adapter.resolve(d, ctx, step, provider)
}
func replayMaterial(d recordingDeployment, _ context.Context, step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	target, exists := d.targets[step.Target]
	if !exists {
		return planner.StepMaterial{}, errors.New("target does not resolve to a registered HTTP endpoint")
	}

	step.Capability = replayRef
	return d.resolveReplay(step, provider, target)
}
func recordMaterial(d recordingDeployment, _ context.Context, step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	target, exists := d.targets[step.Target]
	if !exists {
		return planner.StepMaterial{}, errors.New("target does not resolve to a registered HTTP endpoint")
	}

	if provider.Spec.Implementation != capability.MitmdumpImplementation || provider.Spec.Executor != capability.NativeExecutor {
		return planner.StepMaterial{}, errors.New("recording requires the registered mitmdump process binding")
	}
	// Keep the scenario and frozen identity; the adapter receives its own contract.
	step.Capability = recordingRef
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
	checkChain := false
	for _, s := range execution.Steps {
		_, consumes := s.Inputs["dataset"]
		checkChain = checkChain || consumes || s.AdapterContract.ID == capability.HTTPReplayAdapter
		task := s.AdapterContract.ID == capability.HTTPTaskAdapter
		liveSources[s.ID] = (recordingContract(d.directory, s.Capability) && s.Binding.Readiness == contract.CaptureOpenV1) || (task && s.Binding.Readiness == contract.TaskLiveV1)
		readySources[s.ID] = liveSources[s.ID] || (task && s.Binding.Readiness == contract.TaskRunningV1)
	}
	// Other data-only compositions may still be previewed without being executable.
	if checkChain {
		if err := checkSampleChain(d.directory, execution); err != nil {
			return err
		}
	}
	for _, step := range execution.Steps {
		if step.BudgetMS > execution.BudgetMS {
			return &planner.RelationshipError{Step: step.ID, Field: "budget_ms", Detail: "execution and end processing exceed the batch budget"}
		}
		adapter, ok := d.adapterFor(step.Capability)
		if !ok {
			return &planner.RelationshipError{Step: step.ID, Field: "capability", Detail: "unregistered adapter"}
		}
		if err := adapter.check(d, ctx, execution, step); err != nil {
			return err
		}
		if adapter.ownsDependencies {
			continue
		}
		if step.StopAfter != nil && !d.supportsCaptureStop(execution, step) {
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
				!canFollowLive(step) || len(execution.Steps) != 2 || execution.ModelBudget != nil) {
				return &planner.RelationshipError{Step: step.ID, Field: "dependencies", Detail: "binding exposes no ready evidence or unsupported overlap (requires capture_open_v1 or task_live_v1 and a stoppable task): " + dep.Step}
			}
			if dep.Gate == scenario.WhenReady && !readySources[dep.Step] {
				return &planner.RelationshipError{Step: step.ID, Field: "dependencies", Detail: "missing readiness condition on predecessor " + dep.Step}
			}
		}
	}
	return nil
}

// Operations are a set. Retain the wire order of published V3 bindings so
// reordering a declaration cannot strand an already running operation.
func bindingOperations(actions []contract.Action) []contract.Action {
	order := [...]contract.Action{contract.ActionStart, contract.ActionInspect, contract.ActionStop, contract.ActionCollect, contract.ActionCleanup}
	out := slices.Clone(actions)
	slices.SortFunc(out, func(a, b contract.Action) int {
		return cmp.Compare(slices.Index(order[:], a), slices.Index(order[:], b))
	})
	return out
}

func bindingDigest(provider, executor contract.Ref, declaration contract.Provider, tool, addon string) (string, error) {
	return digestWithOrder(provider, executor, declaration.Metadata, bindingOperations(declaration.Spec.Operations), tool, addon)
}

func digestWithOrder(provider, executor, ref contract.Ref, actions []contract.Action, tool, addon string) (string, error) {
	body, err := json.Marshal(struct {
		Provider, Executor contract.Ref
		ProviderRef        contract.Ref
		Operations         []contract.Action
		ToolDigest         string
		AddonDigest        string
	}{provider, executor, ref, actions, tool, addon})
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

// Register every frozen declaration of a supported process implementation.
// Disabled declarations remain routable for control. StartGuard checks new starts.
func ProcessBindings(directory *catalog.Catalog, implementation, tool, addon string) ([]dispatch.Binding, error) {
	var keys []dispatch.Binding
	for _, decl := range directory.ProvidersImplementing(implementation) {
		if decl.Spec.Executor != capability.NativeExecutor {
			continue
		}
		key, err := processBinding(decl, tool, addon)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil, errors.New("missing process provider declaration for " + implementation)
	}
	return keys, nil
}
func RecordingBindings(directory *catalog.Catalog, settings config.PreviewSettings) ([]dispatch.Binding, error) {
	_, addon, err := mitmdump.Recorder()
	if err != nil {
		return nil, err
	}
	return ProcessBindings(directory, capability.MitmdumpImplementation, settings.RecordingToolSHA256, addon)
}
func ReplayBindings(directory *catalog.Catalog, settings config.PreviewSettings) ([]dispatch.Binding, error) {
	_, addon, err := mitmdump.Replay()
	if err != nil {
		return nil, err
	}
	return ProcessBindings(directory, capability.MitmdumpReplayImplementation, settings.RecordingToolSHA256, addon)
}
func LoadBindings(directory *catalog.Catalog, tool, script string) ([]dispatch.Binding, error) {
	return ProcessBindings(directory, capability.K6Implementation, tool, script)
}

func processBinding(declaration contract.Provider, tool, script string) (dispatch.Binding, error) {
	provider := contract.Ref{ID: declaration.Spec.Implementation, Version: "v1"}
	executor := contract.Ref{ID: declaration.Spec.Executor, Version: "v1"}
	digest, err := bindingDigest(provider, executor, declaration, tool, script)
	return dispatch.Binding{Provider: provider, Executor: executor, Digest: digest}, err
}

// AllowsExecution checks the shape supported by the installed adapters without running a tool.
func AllowsExecution(directory *catalog.Catalog, settings config.PreviewSettings, e planner.Execution) bool {
	return checkAdmission(directory, settings, e) == nil
}

func checkAdmission(directory *catalog.Catalog, settings config.PreviewSettings, e planner.Execution) error {
	if directory == nil || len(e.Steps) == 0 || e.Reset != nil && !matchesReset(settings, e) {
		return runtime.ErrUnsupportedPlan
	}
	if err := e.CheckFrozenInputs(directory); err != nil {
		return errors.Join(runtime.ErrUnsupportedPlan, err)
	}
	if err := checkSampleChain(directory, e); err != nil {
		return errors.Join(runtime.ErrUnsupportedPlan, err)
	}
	d := recordingDeployment{directory: directory}
	for _, step := range e.Steps {
		a, ok := d.adapterFor(step.Capability)
		if !ok || a.previewOnly || !a.complete() || !a.admit(directory, settings, e, step) {
			return runtime.ErrUnsupportedPlan
		}
	}
	return nil
}

// ValidateTrafficPlan checks the frozen steps and their target and input scope.
func ValidateTrafficPlan(ctx context.Context, directory *catalog.Catalog, settings config.PreviewSettings, samples ReplaySampleCatalog, plan planner.Snapshot) error {
	if err := checkAdmission(directory, settings, plan.Execution); err != nil {
		return err
	}
	deployed, err := validateRecordingDeployment(settings)
	if err != nil {
		return err
	}
	deployed.samples = samples
	deployed.directory = directory
	for _, step := range plan.Execution.Steps {
		adapter, _ := deployed.adapterFor(step.Capability)
		declaration, err := planner.FrozenProvider(directory, step)
		if err != nil {
			return errors.Join(runtime.ErrUnsupportedPlan, err)
		}
		current, err := deployed.frozenMaterial(ctx, adapter, declaration, step)
		if err != nil {
			var field *scenario.FieldError
			if errors.As(err, &field) {
				return errors.Join(runtime.ErrUnsupportedPlan, &planner.RelationshipError{Step: step.ID, Field: field.Field, Detail: field.Detail})
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if err != nil || !adapter.matchesTrafficBinding(step, current) {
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

func (d recordingDeployment) frozenMaterial(ctx context.Context, adapter previewAdapter, declaration contract.Provider, step planner.ExecutionStep) (planner.StepMaterial, error) {
	if adapter.restoreLimits != nil {
		adapter.restoreLimits(&d, step)
	}
	values := make(map[string]json.RawMessage, len(step.Parameters))
	for name, value := range step.Parameters {
		values[name] = value.Value
	}
	return d.resolve(ctx, scenario.Step{ID: step.ID, Capability: step.Capability, Target: step.Target.ResourceID,
		Parameters: values, Inputs: step.Inputs, Dependencies: step.Dependencies, StopAfter: step.StopAfter}, declaration)
}
func (a previewAdapter) matchesTrafficBinding(step planner.ExecutionStep, current planner.StepMaterial) bool {
	if step.AdapterContract != current.AdapterContract || step.Target != current.Target || !reflect.DeepEqual(step.Binding, current.Binding) ||
		step.BudgetMS != current.BudgetMS || !maps.Equal(step.Outputs, current.Outputs) || (len(step.Cleanup) != 0) != (len(current.Cleanup) != 0) {
		return false
	}
	return a.matches != nil && a.matches(step, current)
}

func canFollowLive(s planner.ExecutionStep) bool {
	return s.AdapterContract == (contract.Ref{ID: capability.HTTPTaskAdapter, Version: "v1"}) && !s.Binding.InspectOnly
}

func (d recordingDeployment) supportsCaptureStop(plan planner.Execution, parent planner.ExecutionStep) bool {
	stop := parent.StopAfter
	if !recordingContract(d.directory, parent.Capability) || parent.Binding.Readiness != contract.CaptureOpenV1 || len(plan.Steps) != 2 || plan.ModelBudget != nil || stop == nil || (stop.Gate != scenario.AfterSuccess && stop.Gate != scenario.AfterTerminal) {
		return false
	}
	for _, s := range plan.Steps {
		if s.ID != stop.Step || !canFollowLive(s) {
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
