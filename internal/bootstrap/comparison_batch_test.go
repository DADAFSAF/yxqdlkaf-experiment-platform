package bootstrap

import (
	"errors"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestComparisonBatchConsumesBothOutputs(t *testing.T) {
	a := planner.ExecutionStep{ID: "a", Capability: capability.GeneratorRef}
	b := planner.ExecutionStep{ID: "b", Capability: capability.GeneratorRef}
	diff := planner.ExecutionStep{ID: "diff", Capability: capability.ComparisonRef, Inputs: map[string]scenario.Source{"left": {Step: "a", Output: "dataset"}, "right": {Step: "b", Output: "dataset"}}}
	batch := planner.Execution{Steps: []planner.ExecutionStep{a, b, diff}}
	if validateComparisonBatch(nil, batch) != nil {
		t.Fatal("two referenced outputs rejected")
	}
	diff.Inputs["left"] = scenario.Source{Step: "a", Output: "dataset", Coverage: &contract.DatasetRequirement{MinRows: 7}}
	diff.Inputs["right"] = scenario.Source{Step: "b", Output: "dataset", Coverage: &contract.DatasetRequirement{MinRows: 8}}
	batch.Steps[2].Dependencies = []scenario.Dependency{{Step: "a", Gate: scenario.AfterTerminal}, {Step: "b", Gate: scenario.AfterTerminal}}
	if err := checkSampleChain(nil, batch); err != nil {
		t.Fatalf("independent coverage on each comparison input: %v", err)
	}
	for _, bad := range []scenario.Source{{Step: "a", Output: "dataset"}, {Step: "b", Output: "summary"}, {Step: "missing", Output: "dataset"}, {}} {
		diff.Inputs["right"] = bad
		if validateComparisonBatch(nil, batch) == nil {
			t.Fatalf("unused generator accepted: %+v", bad)
		}
	}
	if validateComparisonBatch(nil, planner.Execution{Steps: []planner.ExecutionStep{diff, diff}}) == nil {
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
	if validateComparisonBatch(nil, batch) != nil {
		t.Fatal("reordered sample chain rejected")
	}
	actual.Dependencies[0].Gate = scenario.AfterTerminal
	if validateComparisonBatch(nil, batch) == nil {
		t.Fatal("query could run after unsuccessful replay")
	}
	actual.Dependencies[0].Gate = scenario.AfterSuccess
	play.Inputs["scope"] = query
	if validateComparisonBatch(nil, batch) == nil {
		t.Fatal("wrong source accepted")
	}
	play.Inputs["scope"] = source
	query.Coverage = &contract.DatasetRequirement{MinRows: 1}
	diff.Inputs["right"] = query
	if validateComparisonBatch(nil, batch) == nil {
		t.Fatal("partial query accepted")
	}
}

func TestSampleChainParallelAndSerialReplay(t *testing.T) {
	source := scenario.Source{Step: "expected", Output: "dataset"}
	replay := func(id string) planner.ExecutionStep {
		return planner.ExecutionStep{ID: id, Capability: replayRef, Inputs: map[string]scenario.Source{"scope": source}}
	}
	first, second := replay("first"), replay("second")
	query := planner.ExecutionStep{ID: "query", Capability: capability.GeneratorRef}
	diff := planner.ExecutionStep{ID: "diff", Capability: capability.ComparisonRef, Inputs: map[string]scenario.Source{
		"left": source, "right": {Step: query.ID, Output: "dataset"},
	}}
	check := func(step, field string) {
		t.Helper()
		plan := planner.Execution{Steps: []planner.ExecutionStep{
			diff, first, query, second, {ID: source.Step, Capability: capability.GeneratorRef},
		}}
		err := checkSampleChain(nil, plan)
		if step == "" && err == nil {
			return
		}
		var rel *planner.RelationshipError
		if !errors.As(err, &rel) || rel.Step != step || rel.Field != field {
			t.Fatalf("want %s.%s, got %v", step, field, err)
		}
	}
	query.Dependencies = []scenario.Dependency{{Step: second.ID, Gate: scenario.AfterSuccess}}
	check("query", "dependencies")
	second.Dependencies = []scenario.Dependency{{Step: first.ID, Gate: scenario.AfterSuccess}}
	check("", "")
	second.Dependencies = nil
	query.Dependencies = append(query.Dependencies, scenario.Dependency{Step: first.ID, Gate: scenario.AfterSuccess})
	check("", "")
	first.Inputs["scope"] = scenario.Source{Artifact: &contract.Ref{ID: "old", Version: "v1"}}
	check("first", "inputs.scope")
	delete(first.Inputs, "scope")
	check("first", "inputs.scope")
}

func TestSampleChainStandaloneReplay(t *testing.T) {
	play := planner.ExecutionStep{ID: "play", Capability: replayRef, Inputs: map[string]scenario.Source{
		"sample": {Artifact: &contract.Ref{ID: "capture", Version: "v1"}},
	}}
	plan := planner.Execution{Steps: []planner.ExecutionStep{play}}
	if err := checkSampleChain(nil, plan); err != nil {
		t.Fatal(err)
	}
	play.Inputs["scope"] = scenario.Source{Artifact: &contract.Ref{ID: "old", Version: "v1"}}
	if checkSampleChain(nil, plan) == nil {
		t.Fatal("scoped replay admitted without its producers and comparison")
	}
}

func TestReplaySampleSourceDependsOnComposition(t *testing.T) {
	record := planner.ExecutionStep{ID: "capture", Capability: recordingRef}
	play := planner.ExecutionStep{ID: "play", Capability: replayRef, Inputs: map[string]scenario.Source{
		"sample": {Step: record.ID, Output: "capture"},
	}}
	if err := checkSampleChain(nil, planner.Execution{Steps: []planner.ExecutionStep{record, play}}); err != nil {
		t.Fatalf("standalone recording output rejected: %v", err)
	}
	t.Run("capture has no row coverage", func(t *testing.T) {
		consumer := play
		consumer.Dependencies = []scenario.Dependency{{Step: record.ID, Gate: scenario.AfterTerminal}}
		consumer.Inputs = map[string]scenario.Source{
			"sample": {Step: record.ID, Output: "capture", Coverage: &contract.DatasetRequirement{MinRows: 1}},
		}
		var rel *planner.RelationshipError
		err := checkSampleChain(nil, planner.Execution{Steps: []planner.ExecutionStep{record, consumer}})
		if !errors.As(err, &rel) || rel.Step != play.ID || rel.Field != "inputs.sample" {
			t.Fatalf("expected rejection before execution, got %v", err)
		}
	})
	play.Inputs["scope"] = scenario.Source{Step: "seed", Output: "dataset"}
	for _, steps := range [][]planner.ExecutionStep{{record, play}, {play, record}} {
		var rel *planner.RelationshipError
		err := checkSampleChain(nil, planner.Execution{Steps: steps})
		if !errors.As(err, &rel) || rel.Step != play.ID || rel.Field != "inputs.sample" {
			t.Fatalf("expected the replay input, got %v", err)
		}
	}
}
