package evaluation

import (
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestComparisonNeverJoinsDifferentRepetitions(t *testing.T) {
	side := func(step string) PairSide { return PairSide{Step: step, Attempt: "attempt-" + step} }
	result := Result{Comparisons: []TaskComparison{{Pairs: []PairResult{
		{Repeat: 1, A: side("a1"), B: side("b1")},
		{Repeat: 2, A: side("a2"), B: side("b2")},
	}}}}
	for _, step := range []string{"b2", "a1", "b1", "a2"} {
		result.Remote = append(result.Remote, RemoteObservation{TaskID: step, Step: step, Status: "succeeded"})
	}
	result.Assertions = []RecordCheck{{Step: "a1", TaskID: "a1", Status: "passed"}, {Step: "b2", TaskID: "b2", Status: "passed"}}
	result.evaluateComparisons()
	group := &result.Comparisons[0]
	if group.Comparable != 0 || group.Delta != nil || group.A.Rate != nil || group.B.Rate != nil {
		t.Fatal("unrelated sides formed a pair")
	}
	result.Assertions = append(result.Assertions, RecordCheck{Step: "b1", TaskID: "b1", Status: "failed"})
	result.evaluateComparisons()
	result.evaluateComparisons()
	if group.Comparable != 1 || group.Excluded != 1 || group.A.Planned != 2 || group.B.Passed != 1 || group.B.MatchedPasses != 0 || group.Delta == nil || *group.Delta != -1 {
		t.Fatalf("wrong common denominator or repeated aggregation: %+v", group)
	}
	result.Remote[0].TaskID = "a1"
	result.evaluateComparisons()
	if group.Comparable != 0 || group.Delta != nil || group.Pairs[0].Exclusion != "reused_execution" {
		t.Fatal("duplicate remote execution counted")
	}
}

func TestComparisonRequiresFrozenConditions(t *testing.T) {
	makeStep := func(input string) planner.ExecutionStep {
		return planner.ExecutionStep{Binding: planner.ExecutionBinding{Comparison: &contract.ComparisonProfile{Model: "v1", Tools: "t1", Environment: "e1", ContextField: "context"}},
			Parameters: map[string]planner.FrozenParameter{"input": {Value: []byte(input)}}}
	}
	a := makeStep(`{"context":"a","task":1}`)
	b := makeStep(`{"context":"b","task":2}`)
	if comparisonMismatch(a, b) != "input_changed" {
		t.Fatal("different task inputs accepted")
	}
	b = makeStep(`{"context":"b","task":1}`)
	if comparisonMismatch(a, b) != "" {
		t.Fatal("controlled context change excluded")
	}
	b.Binding.Comparison.Tools = "t2"
	if comparisonMismatch(a, b) != "tools_version_changed" {
		t.Fatal("different tool versions accepted")
	}
}
