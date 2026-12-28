package transport

import (
	"context"
	"errors"
	"net/http"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// PlanReader reads an exact, previously committed plan.
type PlanReader interface {
	Find(context.Context, string) (planner.Snapshot, error)
}

type planStepView struct {
	Basis         planner.SelectionBasis             `json:"basis,omitempty"`
	ExecutionMode string                             `json:"execution_mode,omitempty"`
	Origin        *scenario.Origin                   `json:"origin,omitempty"`
	Resources     *planner.StepResources             `json:"resources,omitempty"`
	Limits        map[string]int64                   `json:"limits,omitempty"`
	Parameters    map[string]planner.FrozenParameter `json:"parameters,omitempty"`
	ID            string                             `json:"step_key"`
	Capability    contract.Ref                       `json:"capability"`
	Provider      contract.Ref                       `json:"provider"`
	Target        planner.TargetIdentity             `json:"target"`
	Location      planner.TargetIdentity             `json:"execution_location"`
	BudgetMS      int64                              `json:"budget_ms"`
	Inputs        map[string]scenario.Source         `json:"inputs,omitempty"`
	Outputs       map[string]planner.Output          `json:"outputs,omitempty"`
	Dependencies  []scenario.Dependency              `json:"dependencies,omitempty"`
	StopAfter     *scenario.Dependency               `json:"stop_after,omitempty"`
}

// RegisterPlanQueries exposes committed plan display fields. Tool specifications
// and raw executor arguments are private to the execution path.
func RegisterPlanQueries(mux *http.ServeMux, repository PlanReader) error {
	if mux == nil || repository == nil {
		return errors.New("plan queries require a repository")
	}
	mux.HandleFunc("GET /api/v3/plans/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || !validSelector(r.PathValue("id")) {
			writeError(w, http.StatusBadRequest, "invalid_plan_query")
			return
		}
		plan, err := repository.Find(r.Context(), r.PathValue("id"))
		if err != nil {
			writeReadErrorCode(w, err, "plan_not_found")
			return
		}
		writePlanView(w, http.StatusOK, plan)
	})
	return nil
}
func writePlanView(w http.ResponseWriter, status int, plan planner.Snapshot) {
	steps := make([]planStepView, 0, len(plan.Execution.Steps))
	for _, step := range plan.Execution.Steps {
		steps = append(steps, planStepView{Basis: step.Basis, ExecutionMode: step.Binding.ExecutionMode, Origin: step.Origin, Resources: step.Resources, ID: step.ID, Capability: step.Capability, Provider: step.Binding.Provider,
			Parameters: step.Parameters, Limits: step.Limits, Target: step.Target, Location: step.Binding.Location, BudgetMS: step.BudgetMS, Inputs: step.Inputs, Outputs: step.Outputs,
			Dependencies: step.Dependencies, StopAfter: step.StopAfter})
	}
	writeJSON(w, status, struct {
		planner.PlanRef
		Eligibility planner.Eligibility  `json:"eligibility,omitempty"`
		Reset       *planner.ResetView   `json:"reset,omitempty"`
		ModelBudget *planner.ModelBudget `json:"model_budget,omitempty"`
		Scenario    contract.Ref         `json:"scenario"`
		ProjectID   string               `json:"project_id"`
		BudgetMS    int64                `json:"budget_ms"`
		Steps       []planStepView       `json:"steps"`
	}{plan.PlanRef, plan.Execution.Eligibility, plan.Execution.Reset.Public(), plan.Execution.ModelBudget, plan.Scenario, plan.Execution.ProjectID, plan.Execution.BudgetMS, steps})
}
