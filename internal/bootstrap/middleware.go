package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// MiddlewareRoute is supplied by the deployment, never by an HTTP caller.
type MiddlewareRoute config.MiddlewareRoute

// ExecutionBinding freezes the Infra controller separately from the target machine.
func (route MiddlewareRoute) ExecutionBinding() (planner.ExecutionBinding, error) {
	var instances []json.RawMessage
	if route.PreflightMS <= 0 || route.DeploymentMS <= 0 || route.ProjectID == "" || !route.Service.Valid() || !route.Target.Valid() || route.PreflightStep == "" || route.DeploymentStep == "" || route.PreflightStep == route.DeploymentStep || json.Unmarshal(route.Instances, &instances) != nil || len(instances) == 0 || len(instances) > 32 {
		return planner.ExecutionBinding{}, errors.New("incomplete middleware route")
	}
	raw, err := json.Marshal(route)
	if err != nil {
		return planner.ExecutionBinding{}, err
	}
	identity := planner.TargetIdentity{Authority: "infra", ResourceID: route.Service.ID, Revision: route.Service.Version}
	impl := contract.Ref{ID: contract.MiddlewareProvider, Version: "v1"}
	return planner.ExecutionBinding{Provider: impl, ProviderImplementation: impl,
		ExecutorImplementation: contract.Ref{ID: "infra-http", Version: "v1"}, ContractDigest: fmt.Sprintf("%x", sha256.Sum256(raw)),
		ExecutionMode: "http", Location: identity, RemoteIdentity: &identity, HandleScope: "middleware-operation"}, nil
}

// Steps describes the registered pair without creating request keys or predicting an Infra ID.
func (route MiddlewareRoute) Steps() ([]planner.ExecutionStep, error) {
	binding, err := route.ExecutionBinding()
	if err != nil {
		return nil, err
	}
	target := planner.TargetIdentity{Authority: "infra", ResourceID: route.Target.ID, Revision: route.Target.Version}
	step := func(id, capability string, ms int64) planner.ExecutionStep {
		return planner.ExecutionStep{ID: id, Capability: contract.Ref{ID: capability, Version: "v1"}, AdapterContract: binding.Provider, Binding: binding, Target: target, BudgetMS: ms}
	}
	pre := step(route.PreflightStep, "infra.middleware.preflight", route.PreflightMS)
	pre.Intent, err = json.Marshal(struct {
		Instances json.RawMessage `json:"instances"`
	}{route.Instances})
	if err != nil {
		return nil, err
	}
	deploy := step(route.DeploymentStep, "infra.middleware.deploy", route.DeploymentMS)
	deploy.Dependencies = []scenario.Dependency{{Step: pre.ID, Gate: scenario.AfterSuccess}}
	deploy.Intent, err = json.Marshal(struct {
		Step string `json:"preflight_step"`
	}{pre.ID})
	if err != nil {
		return nil, err
	}
	return []planner.ExecutionStep{pre, deploy}, nil
}

// Check the stored plan digest first, then compare the registered pair,
// including step roles and machine versions, independently of JSON key order.
func (route MiddlewareRoute) checkPlan(ctx context.Context, runs persistence.Runs, run string) error {
	plan, err := runs.FrozenPlan(ctx, run)
	if err != nil {
		return err
	}
	if plan.Execution.ProjectID != route.ProjectID || len(plan.Execution.Steps) != 2 || plan.Execution.Reset != nil || plan.Execution.ModelBudget != nil {
		return persistence.ErrReceiptConflict
	}
	plan.Execution.Steps, err = route.Steps()
	if err != nil {
		return err
	}
	digest, err := planner.ExecutionDigest(plan.Execution)
	if err != nil {
		return err
	}
	if digest != plan.Digest {
		return persistence.ErrReceiptConflict
	}
	return nil
}

func middlewareTool(route MiddlewareRoute, runs persistence.Runs, pool *executor.StartPool) (dispatch.Binding, *provider.InfraMiddleware, persistence.MiddlewareLedger, error) {
	var empty dispatch.Binding
	if runs.DB == nil {
		return empty, nil, persistence.MiddlewareLedger{}, errors.New("middleware ledger requires storage")
	}
	route.Instances = append(json.RawMessage(nil), route.Instances...)
	frozen, err := route.ExecutionBinding()
	if err != nil {
		return empty, nil, persistence.MiddlewareLedger{}, err
	}
	binding, err := json.Marshal(frozen)
	if err != nil {
		return empty, nil, persistence.MiddlewareLedger{}, err
	}
	key := dispatch.Binding{Provider: frozen.ProviderImplementation, Executor: frozen.ExecutorImplementation, Digest: frozen.ContractDigest}
	ledger := persistence.MiddlewareLedger{Runs: runs, Binding: binding, Digest: key.Digest, PreflightStep: route.PreflightStep,
		DeploymentStep: route.DeploymentStep, Instances: append(json.RawMessage(nil), route.Instances...)}
	tool, err := provider.NewInfraMiddleware(route.Origin, pool, ledger)
	if err != nil {
		return empty, nil, persistence.MiddlewareLedger{}, err
	}

	return key, tool, ledger, nil
}

// MiddlewareDispatcher shares the normal dispatcher with the registered Infra
// routes. Only the exact frozen binding may reach its controller.
func MiddlewareDispatcher(settings []config.MiddlewareRoute, runs persistence.Runs, pool *executor.StartPool, bindings map[dispatch.Binding]dispatch.ProviderBinding, validate func(context.Context, contract.OperationIntent, contract.ExecutionCall) error, allowStart bool) (*dispatch.Dispatcher, error) {
	if bindings == nil || validate == nil {
		return nil, errors.New("missing dispatcher bindings or start guard")
	}
	routes, err := middlewareRoutes(settings)
	if err != nil {
		return nil, err
	}
	type entry struct {
		route  MiddlewareRoute
		ledger persistence.MiddlewareLedger
	}
	entries := map[string]entry{}
	for _, route := range routes {
		key, tool, ledger, err := middlewareTool(route, runs, pool)
		if err != nil {
			return nil, err
		}
		if _, exists := bindings[key]; exists {
			return nil, errors.New("duplicate middleware binding")
		}
		entries[key.Digest] = entry{route, ledger}
		binding := dispatch.ProviderBinding{Control: tool}
		if allowStart {
			binding.Start = tool
		}
		bindings[key] = binding
	}
	return dispatch.New(bindings, func(ctx context.Context, op contract.OperationIntent, c contract.ExecutionCall) error {
		if err := validate(ctx, op, c); err != nil {
			return err
		}
		if c.Provider.ID != contract.MiddlewareProvider {
			return nil
		}
		e, ok := entries[c.BindingDigest]
		if !ok || !allowStart {
			return persistence.ErrReceiptConflict
		}
		if err := e.route.checkPlan(ctx, runs, c.RunID); err != nil {
			return err
		}
		_, err := e.ledger.CheckMiddlewareStart(ctx, op, c)
		return err
	}, func(ctx context.Context, c contract.ControlCall) error {
		if err := runs.ValidateControlDispatch(ctx, c); err != nil {
			return err
		}
		if c.Provider.ID != contract.MiddlewareProvider {
			return nil
		}
		e, ok := entries[c.BindingDigest]
		if !ok {
			return persistence.ErrReceiptConflict
		}
		if err := e.route.checkPlan(ctx, runs, c.RunID); err != nil {
			return err
		}
		_, err := e.ledger.OriginalMiddleware(ctx, c)
		return err
	})
}
