package main

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

// The archived reset wire format is exercised only against this test's
// loopback server, with a dedicated fixture route and its original snapshot.
func fixtureHandoff(runs persistence.Runs, frozen planner.Snapshot, endpoint *resetEndpoint) (*runtime.ResetHandoff, error) {
	pool, err := executor.NewStartPool(1)
	if err != nil {
		return nil, err
	}
	reset := frozen.Execution.Reset
	if reset == nil || reset.Route == nil || *reset.Route != fixtureResetRoute(endpoint.origin) {
		return nil, persistence.ErrResetPending
	}
	source, err := NewInfraReset(endpoint.origin, pool)
	if err != nil {
		return nil, err
	}
	original, err := json.Marshal(reset)
	if err != nil {
		return nil, err
	}
	resolve := func(plan planner.Snapshot, action string, impl, backend contract.Ref, binding json.RawMessage) (*InfraReset, error) {
		if frozen.ID != plan.ID || frozen.Digest != plan.Digest || !reflect.DeepEqual(plan.Execution.Reset, reset) ||
			impl != reset.Route.Provider || backend != reset.Route.Executor || !bytes.Equal(original, binding) {
			return nil, persistence.ErrResetPending
		}
		switch action {
		case "reset":
			return source, nil
		case "check_mount":
			return source.MountCheck(), nil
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

func fixtureResetRoute(origin string) contract.ResetRoute {
	return contract.ResetRoute{Origin: origin, Provider: contract.Ref{ID: "fixture-reset", Version: "v1"}, Executor: contract.Ref{ID: "fixture-http", Version: "v1"}}
}
