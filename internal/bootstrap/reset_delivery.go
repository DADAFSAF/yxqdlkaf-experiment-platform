package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

// NewResetHandoff builds a separate one-slot route from deployment settings.
// It grants neither a site clearance nor permission to admit reset plans.
func NewResetHandoff(runs persistence.Runs, settings config.PreviewSettings) (*runtime.ResetHandoff, error) {
	if settings.Load == nil {
		return nil, nil
	}
	pool, err := executor.NewStartPool(1)
	if err != nil {
		return nil, err
	}
	routes := make(map[contract.ResetRoute]*provider.InfraReset)
	for _, target := range settings.Load.Targets {
		a := target.ResetApproval
		if a == nil || a.Route == nil || a.Route.Origin == "" {
			continue
		}
		r := *a.Route
		if r.Provider != (contract.Ref{ID: "infra-machine-reset", Version: "v1"}) || r.Executor != (contract.Ref{ID: "infra-http", Version: "v1"}) {
			return nil, errors.New("unsupported Infra reset implementation")
		}
		if routes[r] != nil {
			continue
		}
		p, err := provider.NewInfraReset(r.Origin, pool)
		if err != nil {
			return nil, err
		}
		routes[r] = p
	}
	if len(routes) == 0 {
		return nil, nil
	}
	load, err := configuredLoad(settings.Location, settings.Load)
	if err != nil {
		return nil, err
	}
	deployment := recordingDeployment{load: load}
	resolve := func(plan planner.Snapshot, action string, impl, backend contract.Ref, frozen json.RawMessage) (*provider.InfraReset, error) {
		p := plan.Execution.Reset
		if p == nil || p.Route == nil || routes[*p.Route] == nil || impl != p.Route.Provider || backend != p.Route.Executor {
			return nil, persistence.ErrResetPending
		}
		current, err := deployment.resolveReset(plan.Execution, p.Request)
		if err != nil {
			return nil, err
		}
		binding, err := json.Marshal(current)
		if err != nil || !reflect.DeepEqual(current, p) || !bytes.Equal(binding, frozen) {
			return nil, persistence.ErrResetPending
		}
		switch action {
		case "reset":
			return routes[*p.Route], nil
		case "check_mount":
			return routes[*p.Route].MountCheck(), nil
		}
		return nil, persistence.ErrReceiptConflict
	}
	return &runtime.ResetHandoff{Runs: runs, Router: func(plan planner.Snapshot, action string, op contract.OperationIntent, ledger persistence.ResetLedger) (runtime.ExecutionRouter, error) {
		tool, err := resolve(plan, action, op.Provider, op.Executor, op.Binding)
		if err != nil {
			return nil, err
		}
		key := dispatch.Binding{Provider: op.Provider, Executor: op.Executor, Digest: op.BindingDigest}
		return dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{key: {Start: tool}}, func(ctx context.Context, actual contract.OperationIntent, audit contract.ExecutionCall) error {
			if !reflect.DeepEqual(actual, op) {
				return persistence.ErrReceiptConflict
			}
			return ledger.CheckPending(ctx, audit)
		}, nil)
	}, Inspector: func(plan planner.Snapshot, action string, c contract.ControlCall) (runtime.ExecutionRouter, error) {
		tool, err := resolve(plan, action, c.Provider, c.Executor, c.Binding)
		if err != nil {
			return nil, err
		}
		key := dispatch.Binding{Provider: c.Provider, Executor: c.Executor, Digest: c.BindingDigest}
		return dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{key: {Control: tool}}, nil, func(ctx context.Context, actual contract.ControlCall) error {
			if actual.Action != contract.ActionInspect || !reflect.DeepEqual(c, actual) {
				return persistence.ErrReceiptConflict
			}
			return runs.ValidateControlDispatch(ctx, actual)
		})
	}}, nil
}
