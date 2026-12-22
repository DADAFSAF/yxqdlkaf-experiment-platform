package bootstrap

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func isMiddleware(ref contract.Ref) bool {
	return ref.Version == "v1" && (ref.ID == "infra.middleware.preflight" || ref.ID == "infra.middleware.deploy")
}

func middlewareRoutes(settings []config.MiddlewareRoute) (map[string]MiddlewareRoute, error) {
	routes := make(map[string]MiddlewareRoute, len(settings))
	for _, cfg := range settings {
		route := MiddlewareRoute(cfg)
		if _, exists := routes[route.Target.ID]; exists || !executor.ValidManagementOrigin(route.Origin) {
			return nil, errors.New("invalid or duplicate Infra middleware registration")
		}
		route.Instances = slices.Clone(route.Instances)
		if _, err := route.ExecutionBinding(); err != nil {
			return nil, err
		}
		var instances []struct {
			ID           string              `json:"instance_id"`
			Kind         string              `json:"type"`
			Version      string              `json:"version"`
			Mode         string              `json:"mode"`
			Distribution string              `json:"distribution"`
			Roles        map[string][]string `json:"role_bindings"`
			Credentials  json.RawMessage     `json:"credential_bindings"`
		}
		if err := json.Unmarshal(route.Instances, &instances); err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, instance := range instances {
			id := instance.ID
			if id == "" {
				id = instance.Kind
			}
			// Reject incomplete registrations before a browser can freeze an unusable plan.
			if instance.Version == "" || instance.Mode == "" || instance.Distribution == "" || len(instance.Roles) == 0 || instance.Credentials != nil {
				return nil, errors.New("Infra middleware requires version, mode, distribution and role_bindings without credential_bindings")
			}
			if instance.Kind == "" || seen[id] {
				return nil, errors.New("invalid or duplicate Infra middleware instance")
			}
			seen[id] = true
		}
		routes[route.Target.ID] = route
	}
	return routes, nil
}

func (route MiddlewareRoute) material(step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	if route.Target.ID == "" || step.Target != route.Target.ID || provider.Metadata != (contract.Ref{ID: contract.MiddlewareProvider, Version: "v1"}) ||
		provider.Spec.Implementation != contract.MiddlewareProvider || provider.Spec.Executor != "infra-http" {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "target", Detail: "unregistered Infra middleware binding"}
	}
	pair, err := route.Steps()
	if err != nil {
		return planner.StepMaterial{}, err
	}
	for _, expected := range pair {
		if expected.Capability == step.Capability && expected.ID == step.ID {
			return planner.StepMaterial{AdapterContract: expected.AdapterContract, Target: expected.Target, Binding: expected.Binding, BudgetMS: expected.BudgetMS, Intent: expected.Intent}, nil
		}
	}
	return planner.StepMaterial{}, &scenario.FieldError{Field: "id", Detail: "step does not match registered Infra operation"}
}

func (route MiddlewareRoute) validatePair(e planner.Execution, step planner.ExecutionStep) error {
	if route.ProjectID != e.ProjectID || len(e.Steps) != 2 || e.ModelBudget != nil || e.Reset != nil || step.StopAfter != nil ||
		e.Steps[0].ID != route.PreflightStep || e.Steps[1].ID != route.DeploymentStep || e.Steps[0].Target != e.Steps[1].Target ||
		e.Steps[0].Capability.ID != "infra.middleware.preflight" || e.Steps[1].Capability.ID != "infra.middleware.deploy" ||
		len(e.Steps[0].Dependencies) != 0 || !slices.Equal(e.Steps[1].Dependencies, []scenario.Dependency{{Step: route.PreflightStep, Gate: scenario.AfterSuccess}}) {
		return &planner.RelationshipError{Step: step.ID, Field: "dependencies", Detail: "Infra deployment requires its successful preflight on the same registered project and target"}
	}
	return nil
}
