package runtime

import (
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestPairedModelAllowance(t *testing.T) {
	plan := planner.Execution{ModelBudget: &planner.ModelBudget{Limit: 4, Pairs: []planner.ModelPair{{A: "a", B: "b"}}}}
	for _, id := range []string{"a", "b", "next"} {
		plan.Steps = append(plan.Steps, planner.ExecutionStep{ID: id, Limits: map[string]int64{"model_calls": 2}})
	}
	if plan.ValidateModelBudget() == nil {
		t.Fatal("missing terminal gate accepted")
	}
	plan.Steps[1].Dependencies = []scenario.Dependency{{Step: "a", Gate: scenario.AfterTerminal}}
	if err := plan.ValidateModelBudget(); err != nil {
		t.Fatal(err)
	}
	a := newModelAllowance(plan)
	first, ok := a.reserve("a")
	if !ok || a.remaining != 0 {
		t.Fatal("pair not reserved together")
	}
	a.settle(persistence.TrafficCompletion{StepKey: "a", Remote: &evaluation.RemoteObservation{}})
	if _, ok := a.reserve("next"); ok {
		t.Fatal("unknown usage released capacity")
	}
	if second, ok := a.reserve("b"); !ok || second != first {
		t.Fatal("B lost its reservation")
	}
	done := persistence.TrafficCompletion{StepKey: "b", Skipped: true}
	a.settle(done)
	a.settle(done)
	if a.remaining != 2 {
		t.Fatal("non-delivery refunded more than once")
	}
	plan.Steps[1].Limits["tool_calls"] = 1
	if plan.ValidateModelBudget() == nil {
		t.Fatal("unequal budgets accepted")
	}
}
