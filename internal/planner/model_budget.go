package planner

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// ModelBudget is the model call budget shared with saved scenarios.
type ModelBudget = scenario.ModelBudget

// ModelPair identifies one repetition in a model call budget.
type ModelPair = scenario.ModelPair

// ValidateModelBudget requires disjoint pairs with equal ceilings and an
// explicit terminal dependency so B cannot consume its reservation before A.
func (e Execution) ValidateModelBudget() error {
	if e.ModelBudget == nil {
		for _, s := range e.Steps {
			if s.Binding.ScoreFrom != nil {
				return &RelationshipError{Step: s.ID, Field: "model_budget", Detail: "scoring needs a frozen model budget"}
			}
		}
		return nil
	}
	if e.ModelBudget.Limit < 0 {
		return &RelationshipError{Field: "model_budget", Detail: "negative model call limit"}
	}
	steps := make(map[string]ExecutionStep, len(e.Steps))
	for _, step := range e.Steps {
		steps[step.ID] = step
	}
	type repetition struct {
		task   contract.Ref
		number int
	}
	seen := make(map[repetition]bool)
	used := make(map[string]bool)
	for _, pair := range e.ModelBudget.Pairs {
		if pair.Task != nil {
			key := repetition{*pair.Task, pair.Repeat}
			if strings.TrimSpace(pair.Task.ID) == "" || strings.TrimSpace(pair.Task.Version) == "" || pair.Repeat < 1 || seen[key] {
				return &RelationshipError{Step: pair.A, Field: "model_budget.pairs", Detail: "each versioned task requires a unique positive repetition number"}
			}
			seen[key] = true
		} else if pair.Repeat != 0 {
			return &RelationshipError{Step: pair.A, Field: "model_budget.pairs", Detail: "repetition requires a versioned task"}
		}
		a, b := steps[pair.A], steps[pair.B]
		if pair.A == pair.B || used[pair.A] || used[pair.B] || a.Limits["model_calls"] <= 0 ||
			!reflect.DeepEqual(a.Binding.RecordAssertion, b.Binding.RecordAssertion) || !maps.Equal(a.Limits, b.Limits) || a.BudgetMS != b.BudgetMS || a.Capability != b.Capability ||
			!slices.Contains(b.Dependencies, scenario.Dependency{Step: pair.A, Gate: scenario.AfterTerminal}) {
			return &RelationshipError{Step: pair.B, Field: "model_budget.pairs", Detail: "pair requires distinct unused steps, equal positive model limits, equal time budgets, identical record rules and B after_terminal A"}
		}
		used[pair.A], used[pair.B] = true, true
	}
	return e.validateScoring(steps, used)
}
