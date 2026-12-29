package evaluation

import (
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestComparisonMetricCoverageByAttempt(t *testing.T) {
	zero, invalid, tokens, staleCost := int64(0), int64(-1), int64(14), int64(300)
	result := Result{
		Comparisons: []TaskComparison{{Pairs: []PairResult{{
			Repeat: 1, A: PairSide{Step: "a", Attempt: "a1"}, B: PairSide{Step: "b", Attempt: "b1"},
		}}}},
		Remote: []RemoteObservation{
			{Step: "b", AttemptID: "b1", OperationID: "job-b", Status: "succeeded",
				Facts: &contract.RemoteFacts{ExecutionMS: &zero, CostUSDMicros: &zero}},
			{Step: "a", AttemptID: "old", OperationID: "previous", Status: "succeeded",
				Facts: &contract.RemoteFacts{ExecutionMS: &zero, CostUSDMicros: &staleCost}},
			{Step: "a", AttemptID: "a1", OperationID: "job-a", Status: "succeeded",
				Facts: &contract.RemoteFacts{ExecutionMS: &invalid, TotalTokens: &tokens}},
		},
		Assertions: []RecordCheck{
			{Step: "a", AttemptID: "a1", OperationID: "job-a", Status: "failed"},
			{Step: "b", AttemptID: "b1", OperationID: "job-b", Status: "passed"},
		},
	}
	for range 2 {
		result.evaluateComparisons()
		group := result.Comparisons[0]
		if group.A.Executed != 0 || group.A.ExecutionMS.Known != 0 || group.A.CostUSDMicros.Known != 0 ||
			group.A.TotalTokens != (MetricTotal{Known: 1, Sum: tokens}) || group.B.Executed != 1 ||
			group.B.CostUSDMicros != (MetricTotal{Known: 1}) || group.B.TotalTokens.Known != 0 {
			t.Fatalf("crossed coverage: %+v", group)
		}
		if group.Comparable != 1 || group.Delta == nil || *group.Delta != 1 {
			t.Fatalf("unmeasured cost changed verdict: %+v", group)
		}
	}
}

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

func TestComparisonChecksSemanticInput(t *testing.T) {
	step := func(input string) planner.ExecutionStep {
		return planner.ExecutionStep{Binding: planner.ExecutionBinding{Comparison: &contract.ComparisonProfile{ContextField: "context"}},
			Parameters: map[string]planner.FrozenParameter{"input": {Value: []byte(input)}}}
	}
	a := step(`{"context":"a","task":"x"}`)
	for _, tc := range []struct{ input, want string }{
		{`{"context":"\u0061","task":"x"}`, "missing_context_contrast"},
		{`{"context":"b","task":"\u0078"}`, ""},
		{`{"context":null,"task":"x"}`, "missing_context_contrast"},
		{`{"context":"  ","task":"x"}`, "missing_context_contrast"},
		{`{"context":true,"task":"x"}`, "missing_context_contrast"},
		{`{"context":"b","task":true}`, "input_changed"},
	} {
		if got := comparisonMismatch(a, step(tc.input)); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.input, got, tc.want)
		}
	}
}

func TestComparisonUsesUniqueLegacyObservationOnly(t *testing.T) {
	r := Result{Comparisons: []TaskComparison{{Pairs: []PairResult{{Repeat: 1, A: PairSide{Step: "a"}, B: PairSide{Step: "b"}}}}}}
	for _, step := range []string{"a", "b"} {
		r.Remote = append(r.Remote, RemoteObservation{Step: step, OperationID: step, Status: "succeeded"})
		r.Assertions = append(r.Assertions, RecordCheck{Step: step, OperationID: step, Status: "passed"})
	}
	group := &r.Comparisons[0]
	r.evaluateComparisons()
	if group.Comparable != 1 || group.Delta == nil || *group.Delta != 0 {
		t.Fatalf("unique historical pair lost: %+v", group)
	}
	r.Remote = append(r.Remote, r.Remote[0])
	r.evaluateComparisons()
	if group.Comparable != 0 || group.Delta != nil || group.A.Unverified != 1 {
		t.Fatalf("ambiguous historical pair counted: %+v", group)
	}
	r.Comparisons[0].Pairs[0].A.Attempt = "a1"
	r.Remote[0].AttemptID = "a1"
	r.Remote[2].AttemptID = "old-a"
	r.evaluateComparisons()
	if group.Comparable != 0 || group.Pairs[0].A.Reason != "missing_bound_assertion" {
		t.Fatalf("unbound historical check reused: %+v", group)
	}
}

func TestComparisonRejectsReusedAttemptBetweenRepetitions(t *testing.T) {
	r := Result{Comparisons: []TaskComparison{{}}}
	group := &r.Comparisons[0]
	side := func(step, attempt string) PairSide {
		r.Remote = append(r.Remote, RemoteObservation{Step: step, AttemptID: attempt, OperationID: step, Status: "succeeded"})
		r.Assertions = append(r.Assertions, RecordCheck{Step: step, AttemptID: attempt, OperationID: step, Status: "passed"})
		return PairSide{Step: step, Attempt: attempt}
	}
	group.Pairs = []PairResult{{Repeat: 1, A: side("a1", "shared"), B: side("b1", "b1")}, {Repeat: 2, A: side("a2", "a2"), B: side("b2", "shared")}}
	r.evaluateComparisons()
	if group.Comparable != 0 || group.Excluded != 2 || group.Delta != nil || group.Pairs[0].Exclusion != "reused_execution" || group.Pairs[1].Exclusion != "reused_execution" {
		t.Fatalf("attempt reused under distinct remote handles: %+v", group)
	}
}
