package persistence

import (
	"encoding/json"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
)

func TestFrozenReportScope(t *testing.T) {
	ref := evaluation.Evidence{ID: "proof", StepKey: "record", File: contract.Ref{ID: "body", Version: "1"}}
	ids := []string{ref.ID}
	for _, seq := range []int64{0, 12} {
		report := evaluation.Result{ThroughSeq: seq, Pinned: []evaluation.EvidenceResult{{Evidence: ref, Status: "available"}}}
		fixed, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		report.Evidence = []evaluation.EvidenceResult{{Evidence: ref, Status: "verified"}}
		if !matchesFrozenEvidence(fixed, ids, report) {
			t.Fatal("valid report rejected")
		}
		report.Evidence[0].File.Version = "2"
		if matchesFrozenEvidence(fixed, ids, report) {
			t.Fatal("same ID redirected to a different version")
		}
		report.Pinned[0].File.Version = "2"
		if matchesFrozenEvidence(fixed, ids, report) {
			t.Fatal("report substituted its own snapshot")
		}
		report.Pinned[0].Evidence = ref
		report.Evidence[0].Evidence = ref
		report.Evidence[0].BindingMissing = true
		if matchesFrozenEvidence(fixed, ids, report) {
			t.Fatal("accepted changed binding state")
		}
		report.Evidence[0].BindingMissing = false
		report.ThroughSeq++
		if matchesFrozenEvidence(fixed, ids, report) {
			t.Fatal("cutoff changed")
		}
		report.ThroughSeq = seq
		report.Pinned[0].Status = "missing"
		fixed, err = json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if matchesFrozenEvidence(fixed, ids, report) {
			t.Fatal("accepted a verified result for a missing input")
		}
		report.Evidence[0].Status = "missing"
		if !matchesFrozenEvidence(fixed, ids, report) {
			t.Fatal("lost the original missing reference")
		}
	}
}
