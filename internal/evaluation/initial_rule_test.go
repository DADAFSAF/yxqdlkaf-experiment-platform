package evaluation

import (
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestInitialRuleBoundBeforeDigest(t *testing.T) {
	var steps []planner.ExecutionStep
	for _, tc := range []struct{ adapter, rule string }{
		{capability.HTTPRecordAdapter, RecordingRule},
		{capability.HTTPTaskAdapter, HTTPTaskRule},
		{capability.HTTPReplayAdapter, TrafficRule},
		{capability.HTTPLoadAdapter, LoadRule},
		{capability.GeneratorImplementation, GenerationRule},
		{capability.ComparisonAdapter, ComparisonRule},
	} {
		step := planner.ExecutionStep{ID: tc.adapter, AdapterContract: contract.Ref{ID: tc.adapter, Version: "v1"}}
		if InitialRuleV1(append([]planner.ExecutionStep{step}, steps...)) != tc.rule {
			t.Fatal(tc)
		}
		steps = append(steps, step)
		if InitialRuleV1(steps) != tc.rule {
			t.Fatal(tc)
		}
	}
	plan := planner.Execution{Steps: steps, EvaluationRule: InitialRuleV1(steps)}
	a, err := planner.ExecutionDigest(plan)
	if err != nil {
		t.Fatal(err)
	}
	plan.EvaluationRule = GenerationRule
	b, err := planner.ExecutionDigest(plan)
	if err != nil || a == b {
		t.Fatal("rule not bound by digest", err)
	}
}
