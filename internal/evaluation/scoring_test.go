package evaluation

import (
	"encoding/json"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestBoundScorerVerdicts(t *testing.T) {
	for _, tc := range []struct {
		name, status, digest, want string
		pass                       bool
	}{
		{"pass", "succeeded", "d", "passed", true}, {"reject", "succeeded", "d", "failed", false}, {"tool_error", "failed", "d", "evaluation_error", true}, {"changed_output", "succeeded", "other", "unverified", true},
		{"unbound_error", "failed", "other", "unverified", false}, {"unbound_rejection", "succeeded", "other", "unverified", false}, {"missing_score", "missing", "d", "unverified", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rule := contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "v1", Field: "items", Required: []string{"yes"}}
			output := func(pass bool) *contract.RemoteFacts {
				f := &contract.RemoteFacts{Records: &contract.RecordEvidence{Status: "available", Digest: "d"}}
				if pass {
					f.Records.Fingerprints = []string{contract.RecordDigest([]byte("yes"))}
				}
				return f
			}
			r := Result{RunStatus: "completed", Assertions: []RecordCheck{{Step: "sa", AttemptID: "s", ScoreFor: "a", Rule: rule, SourceAttempt: "x", SourceDigest: tc.digest}, {Step: "a", AttemptID: "x", Rule: rule}, {Step: "b", AttemptID: "y", Rule: rule}},
				Remote:      []RemoteObservation{{Step: "b", AttemptID: "y", OperationID: "jb", Status: "succeeded", Facts: output(true)}, {Step: "a", AttemptID: "x", OperationID: "ja", Status: "succeeded", Facts: output(!tc.pass)}},
				Comparisons: []TaskComparison{{Pairs: []PairResult{{A: PairSide{Step: "a", Attempt: "x"}, B: PairSide{Step: "b", Attempt: "y"}}}}}}
			if tc.status != "missing" {
				r.Remote = append(r.Remote, RemoteObservation{Step: "sa", AttemptID: "s", OperationID: "js", Status: tc.status, Facts: output(tc.pass)})
			}
			if effect, _ := r.evaluateRecords(); tc.digest != "d" && effect.Status != "unverified" {
				t.Fatalf("detached score affected overall verdict: %+v", effect)
			}
			raw, _ := json.Marshal(r)
			for range 2 {
				got, err := (&Worker{}).compute(t.Context(), Job{Rule: HTTPTaskRule, FixedInputs: raw})
				if err != nil {
					t.Fatal(err)
				}
				group := got.Comparisons[0]
				if got.Assertions[1].Status != tc.want || group.Pairs[0].A.Status != tc.want || group.Pairs[0].A.OperationID != "ja" || (group.Delta != nil) != (tc.want == "passed" || tc.want == "failed") {
					t.Fatalf("bad assessment: %+v %+v", got.Assertions, group)
				}
			}
		})
	}
}

func TestRepeatedScoringConditions(t *testing.T) {
	task := &contract.Ref{}
	pairs := []planner.ModelPair{{Task: task, A: "a", B: "b"}, {Task: task, A: "c", B: "d"}}
	steps := map[string]planner.ExecutionStep{}
	for _, id := range []string{"a", "b", "c", "d"} {
		contextID := "a"
		if id == "b" || id == "d" {
			contextID = "b"
		}
		steps[id] = planner.ExecutionStep{Binding: planner.ExecutionBinding{Comparison: &contract.ComparisonProfile{Model: "m", Tools: "t", Environment: "e", ContextField: "context"}}, Parameters: map[string]planner.FrozenParameter{"input": {Value: []byte(`{"context":"` + contextID + `","task":1}`)}}}
		steps["s"+id] = planner.ExecutionStep{Binding: planner.ExecutionBinding{ScoreFrom: &planner.ScoreSource{Step: id, Output: "records"}}}
	}
	if got := FreezeComparisons(pairs, steps, nil)[0].Pairs[1].Condition; got != "" {
		t.Fatal(got)
	}
	s := steps["sc"]
	s.BudgetMS = 99
	steps["sc"] = s
	if got := FreezeComparisons(pairs, steps, nil)[0].Pairs[1].Condition; got != "repetition_conditions_changed" || s.Binding.ScoreFrom.Step != "c" {
		t.Fatal(got)
	}
}

func TestScoringPreservesOriginalFormatFailure(t *testing.T) {
	rule := contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "v1", Field: "items", Required: []string{"yes"}}
	r := Result{
		Assertions: []RecordCheck{{Step: "a", AttemptID: "x", Rule: rule}, {Step: "sa", ScoreFor: "a", Rule: rule}},
		Remote:     []RemoteObservation{{Step: "a", AttemptID: "x", OperationID: "ja", Status: "succeeded", Facts: &contract.RemoteFacts{Records: &contract.RecordEvidence{Status: "invalid_format", Digest: "d"}}}},
	}
	effect, _ := r.evaluateRecords()
	if effect.Status != "failed" || r.Assertions[0].Reason != "invalid_format" || r.Assertions[1].Status != "unverified" {
		t.Fatalf("%+v %+v", effect, r.Assertions)
	}
}

func TestScoringIdentityAndRequiredTrace(t *testing.T) {
	const traceA = "0123456789abcdef0123456789abcdef"
	const traceB = "123456789abcdef0123456789abcdef0"
	for _, tc := range []struct {
		name, id, attempt, trace, want string
		comparable                     int
	}{
		{"distinct", "jsb", "sb", traceB, "", 1},
		{"old_scorer_own_handle", "jsb", "sb", traceB, "", 1},
		{"stale_scorer_without_current", "jsb", "sb", traceB, "", 1},
		{"other_step_reuses_paired_attempt", "jsb", "sb", traceB, "reused_execution", 0},
		{"old_scorer_original_handle", "jsb", "sb", traceB, "", 1},
		{"reused_handle", "jsa", "sb", traceB, "a_unverified", 0},
		{"reused_attempt", "jsb", "sa", traceB, "a_unverified", 0},
		{"trace_missing", "jsb", "sb", "", "b_unverified", 0},
		{"trace_zero", "jsb", "sb", "00000000000000000000000000000000", "b_unverified", 0},
		{"trace_invalid", "jsb", "sb", "tb", "b_unverified", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "v1", Field: "items", Required: []string{"yes"}}
			facts := func(trace string) *contract.RemoteFacts {
				return &contract.RemoteFacts{TraceID: trace, Records: &contract.RecordEvidence{Status: "available", Digest: "d", Fingerprints: []string{contract.RecordDigest([]byte("yes"))}}}
			}
			r := Result{
				Assertions: []RecordCheck{{Step: "a", AttemptID: "a", Rule: rule}, {Step: "b", AttemptID: "b", Rule: rule}, {Step: "sa", AttemptID: "sa", ScoreFor: "a", SourceAttempt: "a", SourceDigest: "d", Rule: rule}, {Step: "sb", AttemptID: tc.attempt, ScoreFor: "b", SourceAttempt: "b", SourceDigest: "d", Rule: rule}},
				Remote: []RemoteObservation{
					{Step: "a", AttemptID: "a", OperationID: "ja", Status: "succeeded", Facts: facts(traceA)},
					{Step: "b", AttemptID: "b", OperationID: "jb", Status: "succeeded", Facts: facts(tc.trace)},
					{Step: "sa", AttemptID: "sa", OperationID: "jsa", Status: "succeeded", Facts: facts("")},
					{Step: "sb", AttemptID: tc.attempt, OperationID: tc.id, Status: "succeeded", Facts: facts("")},
				},
				Comparisons: []TaskComparison{{Pairs: []PairResult{{A: PairSide{Step: "a", Attempt: "a", Profile: &contract.ComparisonProfile{RequireTrace: true}}, B: PairSide{Step: "b", Attempt: "b", Profile: &contract.ComparisonProfile{RequireTrace: true}}}}}},
			}
			switch tc.name {
			case "old_scorer_own_handle":
				r.Remote = append(r.Remote, RemoteObservation{Step: "sb", AttemptID: "old-sb", OperationID: "jsb", Status: "succeeded", Facts: facts("")})
			case "stale_scorer_without_current":
				r.Assertions = append(r.Assertions, RecordCheck{Step: "other-score", AttemptID: "current-score", ScoreFor: "other-original", Rule: rule})
				r.Remote = append(r.Remote, RemoteObservation{Step: "other-score", AttemptID: "old-score", OperationID: "ja", Status: "succeeded", Facts: facts("")})
			case "other_step_reuses_paired_attempt":
				r.Remote = append(r.Remote, RemoteObservation{Step: "other-step", AttemptID: "a", OperationID: "other-job", Status: "succeeded", Facts: facts("")})
			case "old_scorer_original_handle":
				r.Remote = append(r.Remote, RemoteObservation{Step: "sb", AttemptID: "old-sb", OperationID: "jb", Status: "succeeded", Facts: facts("")})
			}
			r.evaluateRecords()
			r.evaluateComparisons()
			got := r.Comparisons[0]
			if got.Comparable != tc.comparable || got.Pairs[0].Exclusion != tc.want {
				t.Fatalf("%+v", got)
			}
			if tc.want == "b_unverified" && (got.Pairs[0].B.Reason != "required_trace_missing" || r.Assertions[1].Status != "passed") {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestModelPairRegradePreservesSourceGap(t *testing.T) {
	rule := contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "v1", Field: "items", Required: []string{"yes"}}
	for _, reason := range []string{"source_mismatch", "missing_output", "schema_mismatch", "output_too_large"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			cost := int64(-1)
			input := Result{
				RunStatus: "failed", ThroughSeq: 12,
				Assertions: []RecordCheck{
					{Step: "a", AttemptID: "first", Rule: rule},
					{Step: "score", ScoreFor: "a", Rule: rule, UnavailableReason: "scoring_not_dispatched"},
				},
				Remote: []RemoteObservation{{Step: "a", AttemptID: "first", OperationID: "original", Status: "succeeded",
					Facts: &contract.RemoteFacts{Records: &contract.RecordEvidence{Status: reason}, CostUSDMicros: &cost}}},
				Comparisons: []TaskComparison{{Pairs: []PairResult{{A: PairSide{Step: "a", Attempt: "first"}, B: PairSide{Step: "b"}}}}},
			}
			raw, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			got, err := (&Worker{}).compute(t.Context(), Job{Rule: HTTPTaskRule, FixedInputs: raw})
			if err != nil {
				t.Fatal(err)
			}
			group := got.Comparisons[0]
			if got.Assertions[0].Reason != reason || got.Assertions[1].Reason != "scoring_not_dispatched" ||
				group.Pairs[0].A.Reason != reason || group.Comparable != 0 || group.Delta != nil {
				t.Errorf("source=%s scorer=%s pair=%+v", got.Assertions[0].Reason, got.Assertions[1].Reason, group.Pairs[0])
			}
			if group.A.CostUSDMicros != (MetricTotal{}) {
				t.Errorf("invalid cost counted: %+v", group.A.CostUSDMicros)
			}
		})
	}
}
