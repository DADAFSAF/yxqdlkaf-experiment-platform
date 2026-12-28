package bootstrap

import (
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
	"testing"
)

func TestComparisonBatchConsumesBothOutputs(t *testing.T) {
	a := planner.ExecutionStep{ID: "a", Capability: capability.GeneratorRef}
	b := planner.ExecutionStep{ID: "b", Capability: capability.GeneratorRef}
	diff := planner.ExecutionStep{ID: "diff", Capability: capability.ComparisonRef, Inputs: map[string]scenario.Source{"left": {Step: "a", Output: "dataset"}, "right": {Step: "b", Output: "dataset"}}}
	batch := planner.Execution{Steps: []planner.ExecutionStep{a, b, diff}}
	if !supportedComparisonBatch(nil, batch) {
		t.Fatal("two referenced outputs rejected")
	}
	for _, bad := range []scenario.Source{{Step: "a", Output: "dataset"}, {Step: "b", Output: "summary"}, {Step: "missing", Output: "dataset"}, {}} {
		diff.Inputs["right"] = bad
		if supportedComparisonBatch(nil, batch) {
			t.Fatalf("unused generator accepted: %+v", bad)
		}
	}
	if supportedComparisonBatch(nil, planner.Execution{Steps: []planner.ExecutionStep{diff, diff}}) {
		t.Fatal("two results cannot share a single report field")
	}
}

func TestSampleChainRequiresCompleteQueryAfterEveryReplay(t *testing.T) {
	source := scenario.Source{Step: "expected", Output: "dataset"}
	query := scenario.Source{Step: "actual", Output: "dataset"}
	diff := planner.ExecutionStep{ID: "diff", Capability: capability.ComparisonRef, Inputs: map[string]scenario.Source{"left": source, "right": query}}
	play := planner.ExecutionStep{ID: "play", Capability: replayRef, Inputs: map[string]scenario.Source{"scope": source}}
	actual := planner.ExecutionStep{ID: "actual", Capability: capability.GeneratorRef, Dependencies: []scenario.Dependency{{Step: "play", Gate: scenario.AfterSuccess}}}
	batch := planner.Execution{Steps: []planner.ExecutionStep{diff, actual, play, {ID: "expected", Capability: capability.GeneratorRef}}}
	if !supportedComparisonBatch(nil, batch) {
		t.Fatal("reordered sample chain rejected")
	}
	actual.Dependencies[0].Gate = scenario.AfterTerminal
	if supportedComparisonBatch(nil, batch) {
		t.Fatal("query could run after unsuccessful replay")
	}
	actual.Dependencies[0].Gate = scenario.AfterSuccess
	play.Inputs["scope"] = query
	if supportedComparisonBatch(nil, batch) {
		t.Fatal("wrong source accepted")
	}
	play.Inputs["scope"] = source
	query.Coverage = &contract.DatasetRequirement{MinRows: 1}
	diff.Inputs["right"] = query
	if supportedComparisonBatch(nil, batch) {
		t.Fatal("partial query accepted")
	}
}
