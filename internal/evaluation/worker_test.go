package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestEvidenceExpiryDoesNotRewriteExecutionResult(t *testing.T) {
	for _, tc := range []struct {
		name           string
		openErr        error
		evidenceStatus string
		effect         string
	}{
		{"readable", nil, "verified", "passed"},
		{"expired", artifact.ErrPastRetention, "expired", "unverified"},
		{"missing", artifact.ErrBodyMissing, "missing", "unverified"},
		{"corrupt", artifact.ErrIntegrity, "corrupt", "unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repository := &testEvidenceRepository{}
			source := testBodyReader{err: tc.openErr}
			worker := Worker{Repository: repository, Artifacts: source}
			job := Job{ID: "run-initial", RunID: "run", Rule: RecordingRule,
				FixedInputs: []byte(`{"run_status":"completed","reason":"recording_completed","flow_count":1}`),
				EvidenceIDs: []string{"fixed-evidence"}}
			result, err := worker.compute(t.Context(), job)
			if err != nil {
				t.Fatal(err)
			}
			if result.RunStatus != "completed" || len(result.Evidence) != 1 || result.Evidence[0].Status != tc.evidenceStatus ||
				result.Evidence[0].ID != "fixed-evidence" || repository.reads != 1 {
				t.Fatalf("evaluation changed the frozen execution outcome or inputs: %+v", result)
			}
			dimensions := make(map[string]string)
			for _, d := range result.Dimensions {
				dimensions[d.Name] = d.Status
			}
			if dimensions["execution"] != "passed" || dimensions["effect"] != tc.effect || dimensions["business"] != "not_applicable" {
				t.Fatalf("independent dimensions not preserved: %+v", dimensions)
			}
		})
	}
}

func TestEvaluationTransientArtifactErrorRemainsRetryable(t *testing.T) {
	offline := errors.New("storage unavailable")
	worker := Worker{Repository: &testEvidenceRepository{}, Artifacts: testBodyReader{err: offline}}
	_, err := worker.compute(t.Context(), Job{ID: "eval", RunID: "run", Rule: RecordingRule,
		FixedInputs: []byte(`{"run_status":"completed"}`), EvidenceIDs: []string{"fixed-evidence"}})
	if !errors.Is(err, offline) {
		t.Fatalf("storage failure treated as a known evidence gap: %v", err)
	}
}

func TestReplayStatusMismatchDoesNotRewriteExecutionOutcome(t *testing.T) {
	worker := Worker{Repository: &testEvidenceRepository{}, Artifacts: testBodyReader{}}
	result, err := worker.compute(t.Context(), Job{ID: "eval", RunID: "run", Rule: TrafficRule,
		FixedInputs: []byte(`{"run_status":"completed","reason":"traffic_completed","replay":{"mismatched":1}}`),
		EvidenceIDs: []string{"fixed-evidence"}})
	if err != nil {
		t.Fatal(err)
	}
	dimensions := make(map[string]Dimension)
	for _, dimension := range result.Dimensions {
		dimensions[dimension.Name] = dimension
	}
	if dimensions["execution"].Status != "passed" || dimensions["effect"].Status != "failed" ||
		dimensions["effect"].Reason != "replayed_http_status_changed" || dimensions["evidence"].Status != "passed" {
		t.Fatalf("unexpected replay evaluation: %+v", result)
	}
}

func TestReplayMatchingHTTPLeavesBusinessUnverified(t *testing.T) {
	worker := Worker{Repository: &testEvidenceRepository{}, Artifacts: testBodyReader{}}
	result, err := worker.compute(t.Context(), Job{ID: "eval", RunID: "run", Rule: TrafficRule,
		FixedInputs: []byte(`{"run_status":"completed","replay":{"matched":1}}`), EvidenceIDs: []string{"fixed-evidence"}})
	if err != nil {
		t.Fatal(err)
	}
	status := make(map[string]string)
	for _, dimension := range result.Dimensions {
		status[dimension.Name] = dimension.Status
	}
	if status["effect"] != "passed" || status["business"] != "unverified" {
		t.Fatalf("unexpected replay dimensions: %+v", result.Dimensions)
	}
}

func TestReplayMissingStepCannotPass(t *testing.T) {
	worker := Worker{Repository: &testEvidenceRepository{}, Artifacts: testBodyReader{}}
	result, err := worker.compute(t.Context(), Job{ID: "eval", RunID: "run", Rule: TrafficRule,
		FixedInputs: []byte(`{"run_status":"completed","replay":{"matched":1,"missing_steps":1}}`), EvidenceIDs: []string{"fixed-evidence"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, dimension := range result.Dimensions {
		if dimension.Name == "effect" && dimension.Status == "unverified" && dimension.Reason == "replay_incomplete" {
			return
		}
	}
	t.Fatalf("missing replay coverage was not reported: %+v", result.Dimensions)
}

type testEvidenceRepository struct {
	Repository
	reads int
}

func (r *testEvidenceRepository) FindEvidence(_ context.Context, runID, id string) (Evidence, error) {
	r.reads++
	if runID != "run" || id != "fixed-evidence" {
		return Evidence{}, errors.New("unfrozen evidence requested")
	}
	return Evidence{ID: id, File: contract.Ref{ID: "recording", Version: "1"}}, nil
}

type testBodyReader struct{ err error }

func (r testBodyReader) Open(context.Context, contract.Ref) (io.ReadCloser, error) {
	if r.err != nil {
		return nil, r.err
	}
	return io.NopCloser(strings.NewReader("verified body")), nil
}

func TestSampleReportRetainsStepFacts(t *testing.T) {
	worker := Worker{}
	chain := []SampleStep{
		{Step: "seed", Role: "generation", Status: "failed", FailureCode: "generated_partial", EvidenceID: "seed-dataset"},
		{Step: "send", Role: "replay", Status: "skipped", FailureCode: "prerequisite_unavailable",
			BlockedBy: &SampleBlocker{Step: "seed", Input: "scope", Shortfall: &contract.DatasetShortfall{MinRows: 8, Verified: 7}}},
		{Step: "read", Role: "export", Status: "skipped", FailureCode: "prerequisite_unavailable"},
		{Step: "diff", Role: "comparison", Status: "skipped", FailureCode: "prerequisite_unavailable"},
	}
	for _, facts := range [][]SampleStep{nil, chain} {
		input := Result{RunStatus: "failed", SampleChain: facts, ThroughSeq: 10, Pinned: []EvidenceResult{
			{Evidence: Evidence{ID: "seed-dataset", StepKey: "seed", File: contract.Ref{ID: "seed", Version: "1"}}, Status: "expired"},
		}}
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		result, err := worker.compute(t.Context(), Job{Rule: ComparisonRule, FixedInputs: body, EvidenceIDs: []string{"seed-dataset"}})
		if err != nil || !reflect.DeepEqual(result.SampleChain, facts) || result.DataComparison != nil || result.Dimensions[1].Status != "unverified" {
			t.Fatalf("missing comparison must preserve original facts: %+v %v", result, err)
		}
	}
}

func TestDatasetChainEvaluation(t *testing.T) {
	worker := Worker{Artifacts: testBodyReader{}}
	for _, tc := range []struct {
		rule             string
		steps            []string
		verified         int
		effect, evidence string
	}{
		{GenerationRule, []string{"copy", "original"}, 2, "passed", "passed"},
		{GenerationRule, []string{"original", "copy"}, 1, "failed", "passed"},
		{GenerationRule, []string{"original", "original"}, 2, "unverified", "unverified"},
		{LoadRule, []string{"original", "copy"}, 2, "unverified", "unverified"},
		{LoadRule, []string{"load", "original", "copy"}, 2, "unverified", "passed"},
	} {
		input := Result{RunStatus: "completed", ThroughSeq: 19, Generation: []GenerationSummary{
			{Step: "original", Requested: 2, Reported: 2, Verified: tc.verified}, {Step: "copy", Requested: 2, Reported: 2, Verified: 2}}}
		for _, step := range tc.steps {
			input.Pinned = append(input.Pinned, EvidenceResult{Evidence: Evidence{ID: step, StepKey: step, File: contract.Ref{ID: step, Version: "7"}}, Status: "available"})
		}
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		r, err := worker.compute(t.Context(), Job{Rule: tc.rule, FixedInputs: body, EvidenceIDs: tc.steps})
		if err != nil || r.Dimensions[1].Status != tc.effect || r.Dimensions[2].Status != tc.evidence {
			t.Fatalf("%+v: %+v %v", tc, r.Dimensions, err)
		}
	}
}

func TestReassessmentUsesPinnedFileAndThreshold(t *testing.T) {
	for _, tc := range []struct {
		minimum                int64
		availability, expected string
		openErr                error
	}{
		{2, "available", "passed", nil},
		{3, "available", "failed", nil},
		{2, "expired", "unverified", errors.New("expired snapshot must not be opened")},
		{2, "available", "unverified", artifact.ErrPastRetention},
	} {
		input := Result{RunStatus: "completed", ThroughSeq: 12, FlowCount: 2, Pinned: []EvidenceResult{
			{Evidence: Evidence{ID: "fixed-evidence", File: contract.Ref{ID: "sample", Version: "1"}}, Status: tc.availability},
		}}
		request := Reassessment{Rule: MinimumFlowsRule, MinimumFlows: &tc.minimum}
		if err := request.Apply(RecordingRule, &input); err != nil {
			t.Fatal(err)
		}
		fixed, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		repo := &testEvidenceRepository{}
		worker := Worker{Repository: repo, Artifacts: testBodyReader{err: tc.openErr}}
		result, err := worker.compute(t.Context(), Job{RunID: "run", Rule: request.Rule, FixedInputs: fixed, EvidenceIDs: []string{"fixed-evidence"}})
		if err != nil || repo.reads != 0 || result.Dimensions[1].Status != tc.expected || result.Evidence[0].File.ID != "sample" {
			t.Fatalf("unexpected reassessment: %+v, %v", result, err)
		}
	}
}

func TestEvaluationBindsAssertionAndComparisonToFrozenAttempt(t *testing.T) {
	rule := contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "items/1", Field: "items", Required: []string{"item"}}
	makeTask := func(step, attempt, taskID string, calls int64, hasItem bool) RemoteObservation {
		records := &contract.RecordEvidence{Digest: "digest", Status: "available"}
		if hasItem {
			records.Fingerprints = []string{contract.RecordDigest([]byte("item"))}
		}
		return RemoteObservation{Step: step, AttemptID: attempt, TaskID: taskID, Status: "succeeded",
			Facts: &contract.RemoteFacts{ModelCalls: &calls, Records: records}}
	}
	a := makeTask("a", "attempt-a", "task-a", 2, false)
	b := makeTask("b", "attempt-b", "task-b", 3, true)
	old := makeTask("a", "old-attempt", "old-task", 99, true)
	legacy := a
	legacy.AttemptID = ""
	for _, tc := range []struct {
		name, status, reason, task string
		observations               []RemoteObservation
		comparable                 int
		calls                      int64
	}{
		{"older observation arrives last", "failed", "missing_required_records", a.TaskID,
			[]RemoteObservation{a, b, old}, 1, 2},
		{"stale handle matches current side", "failed", "missing_required_records", a.TaskID,
			[]RemoteObservation{makeTask("a", "old-attempt", a.TaskID, 99, true), a, b}, 1, 2},
		{"stale handle matches other side", "failed", "missing_required_records", a.TaskID,
			[]RemoteObservation{b, a, makeTask("a", "old-attempt", b.TaskID, 99, true)}, 1, 2},
		{"only wrong attempt", "unverified", "attempt_mismatch", "",
			[]RemoteObservation{b, old}, 0, 0},
		{"same attempt has competing observations", "unverified", "ambiguous_attempt", "",
			[]RemoteObservation{a, b, makeTask("a", a.AttemptID, old.TaskID, 99, true)}, 0, 0},
		{"legacy payload with one observation", "failed", "missing_required_records", a.TaskID,
			[]RemoteObservation{legacy, b}, 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixed, err := json.Marshal(Result{
				RunStatus: "completed",
				Remote:    tc.observations,
				Assertions: []RecordCheck{
					{Step: a.Step, AttemptID: a.AttemptID, Rule: rule},
					{Step: b.Step, AttemptID: b.AttemptID, Rule: rule},
				},
				Comparisons: []TaskComparison{{Pairs: []PairResult{{Repeat: 1,
					A: PairSide{Step: a.Step, Attempt: a.AttemptID},
					B: PairSide{Step: b.Step, Attempt: b.AttemptID},
				}}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			result, err := (&Worker{}).compute(t.Context(), Job{RunID: "run", Rule: HarnessRule, FixedInputs: fixed})
			if err != nil {
				t.Fatal(err)
			}
			assertion, group := result.Assertions[0], result.Comparisons[0]
			side := group.Pairs[0].A
			if assertion.TaskID != tc.task || assertion.Status != tc.status || assertion.Reason != tc.reason ||
				side.TaskID != tc.task || side.Status != tc.status || side.Reason != tc.reason ||
				group.Comparable != tc.comparable || group.A.ModelCalls.Sum != tc.calls {
				t.Fatalf("assertion or comparison used another attempt: %+v %+v", assertion, group)
			}
			if tc.comparable == 0 && (group.Delta != nil || group.A.ModelCalls.Known != 0 || group.Pairs[0].Exclusion != "a_unverified") {
				t.Fatalf("unbound attempt contributed to the result: %+v", group)
			}
		})
	}
}

func TestRecordingRequiresCompleteEvidence(t *testing.T) {
	for _, status := range []string{"available", "expired", "missing", "corrupt"} {
		t.Run(status, func(t *testing.T) {
			input := Result{RunStatus: "completed", ThroughSeq: 10, FlowCount: 2, Pinned: []EvidenceResult{
				{Evidence: Evidence{ID: "a", File: contract.Ref{ID: "first", Version: "1"}}, Status: "available"},
				{Evidence: Evidence{ID: "b", File: contract.Ref{ID: "second", Version: "1"}}, Status: status},
			}}
			fixed, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			worker := Worker{Repository: &testEvidenceRepository{}, Artifacts: testBodyReader{}}
			result, err := worker.compute(t.Context(), Job{RunID: "run", Rule: RecordingRule, FixedInputs: fixed, EvidenceIDs: []string{"a", "b"}})
			if err != nil {
				t.Fatal(err)
			}
			want := "unverified"
			if status == "available" {
				want = "passed"
			}
			got := map[string]string{}
			for _, d := range result.Dimensions {
				got[d.Name] = d.Status
			}
			if got["execution"] != "passed" || got["evidence"] != want || got["effect"] != want || len(result.Evidence) != 2 {
				t.Fatalf("partial recording evidence incorrectly assessed: %v", got)
			}
		})
	}
}

func TestHTTPComparisonRecomputesPinnedEvidence(t *testing.T) {
	rule := contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "v1", Field: "items", Required: []string{"abc"}}
	observation := func(step, status string, calls int64) RemoteObservation {
		return RemoteObservation{Step: step, AttemptID: "attempt-" + step, OperationID: "job-" + step, Status: "succeeded",
			Facts: &contract.RemoteFacts{ModelCalls: &calls, Records: &contract.RecordEvidence{
				Status: status, Digest: "digest", Fingerprints: []string{contract.RecordDigest([]byte("abc"))}}}}
	}
	a, b := observation("a", "available", 0), observation("b", "available", 2)
	stale := observation("a", "available", 9)
	stale.AttemptID = "old"
	input := Result{RunStatus: "completed",
		Assertions:  []RecordCheck{{Step: "a", AttemptID: a.AttemptID, Rule: rule}, {Step: "b", AttemptID: b.AttemptID, Rule: rule}},
		Comparisons: []TaskComparison{{Pairs: []PairResult{{Repeat: 1, A: PairSide{Step: "a", Attempt: a.AttemptID}, B: PairSide{Step: "b", Attempt: b.AttemptID}}}}},
	}
	// Each worker receives the saved input for its own evaluation. Neither a
	// restart nor a concurrent regrade should change another version's result.
	for _, tc := range []struct {
		name               string
		tasks              []RemoteObservation
		missing, duplicate bool
	}{
		{"first_version", []RemoteObservation{b, observation("a", "missing_output", 0)}, true, false},
		{"regrade", []RemoteObservation{b, stale, a}, false, false},
		{"restart", []RemoteObservation{a, b, stale}, false, false},
		{"conflicting_rules", []RemoteObservation{a, b}, false, true},
	} {
		snapshot := input
		snapshot.Remote = tc.tasks
		if tc.duplicate {
			other := snapshot.Assertions[0]
			other.Rule.Required = []string{"other"}
			snapshot.Assertions = append(snapshot.Assertions, other)
		}
		raw, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := (&Worker{}).compute(t.Context(), Job{RunID: "same-run", Rule: HTTPTaskRule, FixedInputs: raw})
			if err != nil {
				t.Fatal(err)
			}
			group := got.Comparisons[0]
			if group.A.ModelCalls != (MetricTotal{Known: 1, Sum: 0}) || group.B.ModelCalls != (MetricTotal{Known: 1, Sum: 2}) {
				t.Fatalf("wrong task usage: %+v", group)
			}
			if tc.missing || tc.duplicate {
				if group.Comparable != 0 || group.Delta != nil || group.A.Unverified != 1 {
					t.Fatalf("scored without a unique check: %+v", group)
				}
			} else if group.Comparable != 1 || group.Delta == nil || *group.Delta != 0 || group.A.MatchedPasses != 1 || group.B.MatchedPasses != 1 {
				t.Fatalf("lost matched HTTP observations: %+v", group)
			}
		})
	}
}
