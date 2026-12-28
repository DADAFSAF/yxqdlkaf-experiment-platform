package runtime

import (
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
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

func TestModelUsageControlsNextPair(t *testing.T) {
	plan := planner.Execution{ModelBudget: &planner.ModelBudget{Limit: 4, Pairs: []planner.ModelPair{{A: "a", B: "b"}, {A: "c", B: "d"}}}}
	for _, id := range []string{"a", "b", "c", "d"} {
		plan.Steps = append(plan.Steps, planner.ExecutionStep{ID: id, Limits: map[string]int64{"model_calls": 2}})
	}
	for _, pair := range plan.ModelBudget.Pairs {
		for i := range plan.Steps {
			if plan.Steps[i].ID == pair.B {
				plan.Steps[i].Dependencies = []scenario.Dependency{{Step: pair.A, Gate: scenario.AfterTerminal}}
			}
		}
	}
	if err := plan.ValidateModelBudget(); err != nil {
		t.Fatal(err)
	}
	zero, one, excess := int64(0), int64(1), int64(3)
	for _, tc := range []struct {
		name  string
		calls *int64
		next  bool
	}{
		{"unknown", nil, false}, {"confirmed_zero", &zero, true}, {"one", &one, false}, {"above_limit", &excess, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newModelAllowance(plan)
			reservation, ok := a.reserve("a")
			if !ok || a.remaining != 0 || !(activeSteps{"a": {}}).conflicts(plan.Steps[2], a, nil) {
				t.Fatal("shared budget may be consumed concurrently")
			}
			settle := func(step string, calls *int64) {
				c := persistence.TrafficCompletion{StepKey: step, Remote: &evaluation.RemoteObservation{Facts: &contract.RemoteFacts{ModelCalls: calls}}}
				a.settle(c)
				a.settle(c)
			}
			settle("a", tc.calls)
			if b, ok := a.reserve("b"); !ok || b != reservation {
				t.Fatal("lost B reservation")
			}
			settle("b", &zero)
			if _, ok := a.reserve("c"); ok != tc.next || a.remaining > 4 {
				t.Fatalf("incorrect next pair admission: admitted=%v remaining=%d", ok, a.remaining)
			}
		})
	}
}
