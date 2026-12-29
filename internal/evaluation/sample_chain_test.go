package evaluation

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Sample reports reuse the original step facts even when evidence is
// rechecked in a different order or no longer available.
func TestSampleComparisonEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, want string
	}{
		{"initial", "passed"}, {"matched", "passed"}, {"duplicate and missing", "failed"},
		{"wrong step", "unverified"}, {"missing export", "unverified"},
		{"partial export", "unverified"}, {"interrupted", "unverified"},
		{"missing replay", "unverified"}, {"duplicate evidence", "unverified"},
		{"parallel replays", "passed"}, {"timeout", "unverified"},
		{"duplicate step", "unverified"},
		{"expired", "unverified"}, {"legacy", "passed"},
		{"initial http mismatch", "failed"}, {"review http mismatch", "failed"},
		{"http mismatch missing sibling", "failed"}, {"http mismatch expired", "unverified"},
		{"http mismatch wrong step", "unverified"}, {"http mismatch expired export", "failed"},
		{"unknown response", "unverified"}, {"not sent", "unverified"},
		{"no responses", "unverified"}, {"independent request count", "passed"},
		{"short comparison", "unverified"}, {"export count drift", "unverified"},
		{"incomplete key coverage", "unverified"}, {"partial declared complete", "unverified"},
		{"negative missing count", "unverified"}, {"negative replay count", "unverified"},
		{"full declared partial", "unverified"}, {"unexplained field differences", "unverified"},
		{"http mismatch cancelled", "failed"}, {"http mismatch legacy", "unverified"},
		{"http mismatch parallel expired", "unverified"}, {"http mismatch unfinished", "failed"},
		{"standalone comparison", "passed"}, {"standalone short coverage", "unverified"},
		{"legacy incomplete count", "unverified"}, {"legacy extra duplicate rows", "unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts := Result{
				RunStatus: "failed", Reason: "generated_partial", ThroughSeq: 50,
				SampleChain: []SampleStep{
					{Step: "seed", Role: "generation", Status: "failed", FailureCode: "generated_partial", EvidenceID: "seed-data"},
					{Step: "send", Role: "replay", Status: "succeeded", EvidenceID: "play-result"},
					{Step: "read", Role: "export", Status: "succeeded", EvidenceID: "export-data"},
					{Step: "diff", Role: "comparison", Status: "succeeded", EvidenceID: "diff-result"},
				},
				Generation: []GenerationSummary{
					{Step: "read", Requested: 7, Reported: 7, Verified: 7},
					{Step: "seed", Requested: 10, Reported: 10, Verified: 7},
				},
				Replay:         &ReplayCounts{Matched: 7},
				DataComparison: &contract.ComparisonCounts{LeftRows: 7, RightRows: 7, FieldCompared: 7},
			}
			for _, s := range facts.SampleChain {
				facts.Pinned = append(facts.Pinned, EvidenceResult{Status: "available", Evidence: Evidence{
					ID: s.EvidenceID, StepKey: s.Step, File: contract.Ref{ID: s.Step, Version: "3"},
				}})
			}
			switch tc.name {
			case "initial":
				facts.ThroughSeq = 0
			case "initial http mismatch":
				facts.ThroughSeq, facts.RunStatus, facts.Reason = 0, "completed", "comparison_completed"
				facts.SampleChain[0].Status, facts.SampleChain[0].FailureCode = "succeeded", ""
				facts.Generation[1].Requested, facts.Generation[1].Reported = 7, 7
				fallthrough
			case "review http mismatch":
				facts.Replay.Matched, facts.Replay.Mismatched = 6, 1
			case "http mismatch missing sibling", "http mismatch unfinished", "http mismatch cancelled":
				facts.Replay = &ReplayCounts{Matched: 6, Mismatched: 1, MissingSteps: 1}
				facts.SampleChain = facts.SampleChain[:2]
				facts.Pinned = facts.Pinned[:2]
				facts.Generation, facts.DataComparison = facts.Generation[1:], nil
				if tc.name == "http mismatch missing sibling" {
					facts.SampleChain = append(facts.SampleChain, SampleStep{
						Step: "other", Role: "replay", Status: "failed", FailureCode: "deadline_exceeded",
					})
				}
				if tc.name == "http mismatch cancelled" {
					facts.RunStatus, facts.Reason = "cancelled", "run_cancelled"
				}
			case "http mismatch expired":
				facts.Replay.Mismatched, facts.Pinned[1].Status = 1, "expired"
			case "http mismatch wrong step":
				facts.Replay.Mismatched, facts.Pinned[1].StepKey = 1, "diff"
			case "http mismatch expired export":
				facts.Replay.Mismatched, facts.Pinned[2].Status = 1, "expired"
			case "http mismatch legacy":
				facts.Replay.Mismatched, facts.SampleChain = 1, nil
			case "standalone comparison", "standalone short coverage":
				facts.RunStatus, facts.Reason = "completed", "comparison_completed"
				facts.SampleChain, facts.Replay, facts.Generation = nil, nil, nil
				facts.Pinned = facts.Pinned[3:]
				if tc.name == "standalone short coverage" {
					facts.DataComparison.FieldCompared--
				}
			case "unknown response":
				facts.Replay.Matched, facts.Replay.Unknown = 6, 1
			case "not sent":
				facts.Replay.Matched, facts.Replay.NotSent = 6, 1
			case "no responses":
				facts.Replay.Matched = 0
			case "independent request count":
				facts.Replay.Matched = 1
			case "short comparison":
				facts.DataComparison = &contract.ComparisonCounts{LeftRows: 6, RightRows: 6, FieldCompared: 6}
			case "incomplete key coverage":
				facts.DataComparison.FieldCompared = 6
			case "negative missing count":
				facts.DataComparison.FieldCompared, facts.DataComparison.Missing = 6, -1
			case "negative replay count":
				facts.Replay.Matched, facts.Replay.Mismatched = -1, 1
			case "partial declared complete":
				facts.SampleChain[0].Status, facts.SampleChain[0].FailureCode = "succeeded", ""
			case "full declared partial":
				facts.Generation[1].Requested, facts.Generation[1].Reported = 7, 7
			case "unexplained field differences":
				facts.DataComparison.FieldDifferenceItems = 1
			case "export count drift":
				facts.Generation[0] = GenerationSummary{Step: "read", Requested: 8, Reported: 8, Verified: 8}
			case "duplicate and missing":
				facts.DataComparison.RightDuplicates, facts.DataComparison.Missing = 1, 1
			case "wrong step":
				facts.Pinned[1].StepKey, facts.Pinned[3].StepKey = "diff", "send"
			case "missing export":
				facts.Pinned = append(facts.Pinned[:2], facts.Pinned[3])
			case "partial export":
				facts.Generation[0].Verified = 6
			case "missing replay":
				facts.Replay.MissingSteps = 1
			case "duplicate evidence":
				facts.Pinned[3].ID = facts.Pinned[1].ID
				facts.SampleChain[3].EvidenceID = facts.Pinned[1].ID
			case "parallel replays", "duplicate step", "http mismatch parallel expired":
				facts.SampleChain = append(facts.SampleChain, SampleStep{
					Step: "second", Role: "replay", Status: "succeeded", EvidenceID: "other-result",
				})
				facts.Pinned = append(facts.Pinned, EvidenceResult{Status: "available", Evidence: Evidence{
					ID: "other-result", StepKey: "second", File: contract.Ref{ID: "second", Version: "1"},
				}})
				facts.Pinned[1], facts.Pinned[4] = facts.Pinned[4], facts.Pinned[1]
				if tc.name == "http mismatch parallel expired" {
					facts.Replay.Mismatched, facts.Pinned[1].Status = 1, "expired"
				}
				if tc.name == "duplicate step" {
					facts.SampleChain[4].Step = "send"
					facts.Pinned[1].StepKey = "send"
				}
			case "timeout":
				facts.SampleChain[2].Status = "failed"
				facts.SampleChain[2].FailureCode = "deadline_exceeded"
			case "interrupted":
				facts.SampleChain[1].Status = "failed"
				facts.SampleChain[1].FailureCode = "recovery_result_unconfirmed"
			case "expired":
				facts.Pinned[2].Status = "expired"
			case "legacy":
				facts.SampleChain = nil
			case "legacy incomplete count":
				facts.SampleChain = nil
				facts.DataComparison.Missing = -1
			case "legacy extra duplicate rows":
				facts.SampleChain = nil
				facts.DataComparison.RightExtraRows = 1
			}
			body, err := json.Marshal(facts)
			if err != nil {
				t.Fatal(err)
			}
			repo := &sampleReview{job: Job{ID: "review", RunID: "run", Rule: ComparisonRule, FixedInputs: body}}
			repo.index = make(map[string]Evidence)
			for _, e := range facts.Pinned {
				repo.job.EvidenceIDs = append(repo.job.EvidenceIDs, e.ID)
				repo.index[e.ID] = e.Evidence
			}
			w := Worker{Repository: repo, Artifacts: testBodyReader{}}
			if err := w.Sweep(t.Context()); err != nil {
				t.Fatal(err)
			}
			got := repo.report
			if (facts.ThroughSeq == 0 && repo.lookups != len(facts.Pinned)) || (facts.ThroughSeq != 0 && repo.lookups != 0) {
				t.Fatalf("unexpected live evidence lookups: %d", repo.lookups)
			}
			if len(got.Dimensions) < 3 || got.Dimensions[1].Status != tc.want ||
				got.RunStatus != facts.RunStatus || got.Reason != facts.Reason || !reflect.DeepEqual(got.Replay, facts.Replay) ||
				(tc.want == "failed" && facts.Replay != nil && facts.Replay.Mismatched > 0 && got.Dimensions[1].Reason != "replayed_http_status_changed") ||
				(tc.want == "unverified" && got.Dimensions[2].Status != "unverified") ||
				!reflect.DeepEqual(got.SampleChain, facts.SampleChain) || !reflect.DeepEqual(got.DataComparison, facts.DataComparison) {
				t.Fatalf("want %s and original facts, got %+v", tc.want, got.Dimensions)
			}
		})
	}
}

type sampleReview struct {
	Repository
	index   map[string]Evidence
	lookups int
	job     Job
	report  Result
}

func (s *sampleReview) FindEvidence(_ context.Context, runID, id string) (Evidence, error) {
	s.lookups++
	if e, ok := s.index[id]; ok && runID == s.job.RunID {
		return e, nil
	}
	return Evidence{}, artifact.ErrNotIndexed
}

func (s *sampleReview) PendingEvaluations(context.Context, int) ([]string, error) {
	return []string{s.job.ID}, nil
}

func (s *sampleReview) Begin(context.Context, string, int) (Job, bool, error) {
	return s.job, true, nil
}

func (s *sampleReview) Publish(_ context.Context, _ Job, result Result) error {
	s.report = result
	return nil
}
