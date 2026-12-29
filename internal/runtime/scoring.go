package runtime

import (
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

// The scheduler calls this only for entries in its committed completion map.
func scoreEvidence(run, step string, c persistence.TrafficCompletion) (contract.ScoreEvidence, bool) {
	t := c.Remote
	if run == "" || c.RunID != run || c.StepKey != step || c.Skipped || c.FailureCode != "" ||
		t == nil || !t.MatchesAttempt(step, c.AttemptID) || t.Status != "succeeded" || t.LocalErrorCode != "" ||
		t.Facts == nil || t.Facts.Records == nil {
		return contract.ScoreEvidence{}, false
	}
	records := *t.Facts.Records
	if records.Status != "available" || records.Digest == "" {
		return contract.ScoreEvidence{}, false
	}
	records.Fingerprints = slices.Clone(records.Fingerprints)
	return contract.ScoreEvidence{Run: run, Step: step, Attempt: c.AttemptID, Task: t.RemoteID(), Records: records}, true
}
