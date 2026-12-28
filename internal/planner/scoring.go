package planner

import (
	"reflect"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// ScoreSource points to the immutable redacted record set of one completed step.
type ScoreSource struct {
	Step     string `json:"step"`
	Output   string `json:"output"`
	Optional bool   `json:"optional,omitempty"`
}

func (e Execution) validateScoring(steps map[string]ExecutionStep, paired map[string]bool) error {
	scores := map[string]ExecutionStep{}
	for _, s := range e.Steps {
		src := s.Binding.ScoreFrom
		if src == nil {
			continue
		}
		parent, ok := steps[src.Step]
		_, duplicate := scores[src.Step]
		if !ok || duplicate || src.Step == s.ID || paired[s.ID] || src.Output != "records" || parent.Binding.ScoreFrom != nil ||
			parent.Limits["model_calls"] <= 0 || parent.Binding.RecordAssertion == nil || s.Binding.RecordAssertion == nil || s.Limits["model_calls"] <= 0 ||
			!slices.Contains(s.Dependencies, scenario.Dependency{Step: src.Step, Gate: scenario.AfterSuccess}) {
			return &RelationshipError{Step: s.ID, Field: "parameters.scoreFrom", Detail: "one scorer per records output requires after_success on its original task"}
		}
		scores[src.Step] = s
	}
	for _, pair := range e.ModelBudget.Pairs {
		a, hasA := scores[pair.A]
		b, hasB := scores[pair.B]
		if !hasA && !hasB {
			continue
		}
		if !hasA || !hasB || a.Binding.ScoreFrom.Optional != b.Binding.ScoreFrom.Optional || a.Target != b.Target || a.Binding.ContractDigest != b.Binding.ContractDigest ||
			a.BudgetMS != b.BudgetMS || !reflect.DeepEqual(a.Limits, b.Limits) || !reflect.DeepEqual(a.Binding.RecordAssertion, b.Binding.RecordAssertion) || !reflect.DeepEqual(a.Intent, b.Intent) {
			return &RelationshipError{Step: pair.B, Field: "parameters.scoreFrom", Detail: "paired tasks require matching independent scoring conditions"}
		}
	}
	return nil
}
