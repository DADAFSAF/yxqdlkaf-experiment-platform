package bootstrap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"regexp"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type latencyDeployment map[string]config.LatencyTarget

var proxyName = regexp.MustCompile("^[a-zA-Z0-9_-][a-zA-Z0-9._-]{0,127}$")

func configuredLatency(targets []config.LatencyTarget, load *loadDeployment) (latencyDeployment, error) {
	routes := make(latencyDeployment, len(targets))
	for _, t := range targets {
		if load == nil || !validLoadResource(t.Registration) || !validLoadResource(t.Instance) ||
			!validLoadResource(t.ObservationSource) || !loadIdentifier(t.ToolVersion) ||
			!proxyName.MatchString(t.ProxyName) || t.Direction != "downstream" || routes[t.ID].ID != "" {
			return nil, errors.New("invalid or duplicate response latency route")
		}
		source, ok := load.targets[t.LoadTarget.ID]
		if !ok || source.Registration != t.LoadTarget || source.ProjectID != t.ProjectID || source.ResetScope != t.ResetScope {
			return nil, errors.New("latency route does not match its registered load target, project and reset scope")
		}
		if t.MaxLatencyMS < 1 || t.MaxLatencyMS > math.MaxInt32 || t.MaxDurationSeconds < 1 || t.MaxDurationSeconds > math.MaxInt32 ||
			t.ControlBudgetMS < 1 || t.ControlBudgetMS > math.MaxInt32 {
			return nil, errors.New("latency route requires bounded delay, duration and control budgets")
		}
		routes[t.ID] = t
	}
	return routes, nil
}

func (routes latencyDeployment) resolve(step scenario.Step, p contract.Provider) (planner.StepMaterial, error) {
	if p.Spec.Implementation != capability.ToxiproxyImplementation || p.Spec.Executor != capability.ProxyExecutor {
		return planner.StepMaterial{}, errors.New("unsupported response latency binding")
	}
	t, ok := routes[step.Target]
	if !ok {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "target", Detail: "unregistered response latency route"}
	}
	intent, err := capability.BuildNetworkLatency(step, t.MaxLatencyMS, t.MaxDurationSeconds)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	ref := func(r config.Registration) contract.Ref { return contract.Ref{ID: r.ID, Version: r.Revision} }
	intent.ObservationSource = ref(t.ObservationSource)
	intent.Route = capability.ProxyRoute{Instance: ref(t.Instance), ProxyName: t.ProxyName, ToolVersion: t.ToolVersion,
		Direction: t.Direction, ResetScope: ref(t.ResetScope)}
	payload, err := json.Marshal(intent)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	cleanup, err := json.Marshal(intent.Route)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	binding, err := LatencyBinding(t, p)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	return planner.StepMaterial{
		AdapterContract: contract.Ref{ID: capability.LatencyAdapter, Version: "v1"},
		Binding:         binding,
		Target:          targetIdentity(t.Registration), Intent: payload, Cleanup: cleanup,
		Limits:   map[string]int64{"max_latency_ms": t.MaxLatencyMS, "max_duration_seconds": t.MaxDurationSeconds, "control_budget_ms": t.ControlBudgetMS},
		BudgetMS: intent.DurationSeconds*1000 + t.ControlBudgetMS + intent.RecoveryMS,
	}, nil
}

// checkLatencyPair runs after the generic graph checks. It uses the effective
// parameters after overrides, independent of the order in the scenario.
func (routes latencyDeployment) checkLatencyPair(e planner.Execution, fault planner.ExecutionStep) error {
	invalid := func(field, detail string) error {
		return &planner.RelationshipError{Step: fault.ID, Field: field, Detail: detail}
	}
	if len(e.Steps) != 2 || e.ModelBudget != nil {
		return invalid("dependencies", "expected one load and one latency step")
	}
	load := e.Steps[0]
	if load.ID == fault.ID {
		load = e.Steps[1]
	}
	var intent capability.LatencyIntent
	if err := json.Unmarshal(fault.Intent, &intent); err != nil {
		return err
	}
	if load.ID != intent.LoadStep || load.Capability != capability.HTTPLoadRef || len(load.Dependencies) != 0 || load.StopAfter != nil {
		return invalid("dependencies", "latency requires an independent HTTP load source")
	}
	t, ok := routes[fault.Target.ResourceID]
	if !ok || t.ProjectID != e.ProjectID || targetIdentity(t.LoadTarget) != load.Target || load.Resources == nil ||
		targetIdentity(t.ResetScope) != load.Resources.ResetScope {
		return invalid("target", "proxy route belongs to a different project, load target or reset scope")
	}
	var pressure capability.HTTPLoadIntent
	if err := json.Unmarshal(load.Intent, &pressure); err != nil {
		return err
	}
	c := pressure.Controls
	// The previous closed window must still be fresh when the next one closes.
	// With an exclusive expiry instant, equality also breaks continuity.
	if c.StableMS > c.WindowMS && c.MaxAgeMS <= c.WindowMS {
		return &planner.RelationshipError{Step: load.ID, Field: "parameters.maxAgeMs", Detail: "a multi-window stability gate needs a maximum age greater than the window width"}
	}
	if intent.RecoveryMS%c.WindowMS != 0 {
		return invalid("parameters.recoveryMs", "recovery must cover whole load windows")
	}
	if intent.DurationSeconds*1000 < c.WindowMS {
		return invalid("parameters.durationSeconds", "intervention needs at least one load window")
	}
	// Only active load time is comparable. Do not spend the process cleanup
	// allowance on either the intervention or the recovery observation.
	if c.StableMS+fault.BudgetMS > c.DurationSeconds*1000 {
		return invalid("parameters.recoveryMs", "stable load, intervention, control and recovery exceed the active load duration")
	}
	return nil
}

// LatencyBinding derives the same pinned remote identity for preview and dispatch.
func LatencyBinding(t config.LatencyTarget, p contract.Provider) (planner.ExecutionBinding, error) {
	data, err := json.Marshal(t)
	if err != nil {
		return planner.ExecutionBinding{}, err
	}
	sha := sha256.Sum256(data)
	provider := contract.Ref{ID: p.Spec.Implementation, Version: "v1"}
	executor := contract.Ref{ID: p.Spec.Executor, Version: "v1"}
	digest, err := bindingDigest(provider, executor, p, hex.EncodeToString(sha[:]), "")
	if err != nil {
		return planner.ExecutionBinding{}, err
	}
	instance := targetIdentity(t.Instance)
	return planner.ExecutionBinding{Provider: p.Metadata, ProviderImplementation: provider, ExecutorImplementation: executor,
		ContractDigest: digest, ExecutionMode: "http", Location: instance, RemoteIdentity: &instance, HandleScope: "proxy-rule"}, nil
}
