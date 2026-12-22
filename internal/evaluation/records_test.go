package evaluation

import (
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestRecordAssertionUsesOnlyTheBoundOutput(t *testing.T) {
	rule := contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "items/1", Field: "items", Required: []string{"first", "second"}}
	check := RecordCheck{Step: "a", Rule: rule}
	other := RemoteObservation{Step: "b", TaskID: "another", Status: "succeeded", Facts: &contract.RemoteFacts{Records: &contract.RecordEvidence{
		Digest: "digest", Status: "available", Fingerprints: []string{contract.RecordDigest([]byte("first")), contract.RecordDigest([]byte("second"))},
	}}}
	result := Result{Remote: []RemoteObservation{other, {Step: "a", TaskID: "original", Status: "succeeded"}}, Assertions: []RecordCheck{check}}
	effect, evidence := result.evaluateRecords()
	if effect.Status != "unverified" || evidence.Status != "unverified" || result.Assertions[0].Reason != "missing_output" {
		t.Fatal("another task supplied the missing output")
	}
	result.Remote[1].Facts = &contract.RemoteFacts{Records: &contract.RecordEvidence{Digest: "digest", Status: "available", Fingerprints: other.Facts.Records.Fingerprints[:1]}}
	effect, evidence = result.evaluateRecords()
	got := result.Assertions[0]
	if effect.Status != "failed" || evidence.Status != "passed" || len(got.Missing) != 1 || got.Missing[0] != "second" {
		t.Fatalf("self-reported success overrode independent check: %+v", got)
	}
	result.Assertions[0].Rule.Version = "unknown"
	effect, _ = result.evaluateRecords()
	if effect.Status != "unverified" || result.Assertions[0].Status != "evaluation_error" {
		t.Fatal("broken rule counted as an agent failure")
	}
}

func TestSequenceAndMembership(t *testing.T) {
	rule := contract.RecordAssertion{Version: contract.ExactSequenceV1, Schema: "items/1", Field: "items", Required: []string{"a", "b"}}
	for _, tc := range []struct {
		items  string
		reason string
	}{
		{"ab", "record_sequence_matched"}, {"ba", "record_sequence_mismatch"}, {"aab", "record_sequence_mismatch"}, {"abc", "record_sequence_mismatch"}, {"a", "missing_required_records"},
	} {
		out := &contract.RecordEvidence{Status: "available", Digest: "digest"}
		for _, item := range tc.items {
			out.Fingerprints = append(out.Fingerprints, contract.RecordDigest([]byte(string(item))))
		}
		task := RemoteObservation{TaskID: "task", Step: "step", Facts: &contract.RemoteFacts{Records: out}}
		check := RecordCheck{Step: "step", Rule: rule}
		check.assess(task)
		if check.Reason != tc.reason {
			t.Errorf("%s: %+v", tc.items, check)
		}
		check.Rule.Version = contract.RequiredRecordsV1
		check.assess(task)
		if (check.Status == "passed") != (tc.items != "a") {
			t.Errorf("membership changed for %s", tc.items)
		}
	}
}

func TestSequenceReassessmentIsAtomic(t *testing.T) {
	a := contract.RecordAssertion{Version: contract.ExactSequenceV1, Schema: "items/1", Field: "items", Required: []string{"a", "b"}}
	b := a
	request := Reassessment{Rule: RequiredRecordsRule, Required: []string{"b", "a"}}
	for _, change := range []string{"version", "source", "same"} {
		b = a
		switch change {
		case "version":
			b.Version = contract.RequiredRecordsV1
		case "source":
			b.SourceField = "owner"
		}
		result := Result{Assertions: []RecordCheck{{Rule: a}, {Rule: b}}}
		err := request.Apply(HarnessRule, &result)
		if change != "same" {
			if err != ErrInvalidRule || result.Assertions[0].Rule.Required[0] != "a" {
				t.Fatalf("partial update on %s", change)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		request.Required[0] = "other"
		for _, check := range result.Assertions {
			if check.Rule.Required[0] != "b" || check.Rule.Version != contract.ExactSequenceV1 {
				t.Fatal("lost frozen assertion")
			}
		}
	}
}
