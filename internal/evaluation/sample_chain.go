package evaluation

import "github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"

// A readable file does not establish which step produced it. Scoped replays
// must also prove that the query completed before judging the comparison.
func (r Result) hasSampleChainEvidence() bool {
	// Standalone comparisons and older snapshots also need complete counts.
	c := r.DataComparison
	if c == nil || !validSampleCounts(*c) {
		return false
	}
	if r.Replay != nil && !r.Replay.completeResponses() {
		return false
	}
	if len(r.SampleChain) == 0 {
		// Older mixed reports lack the bindings needed to attribute a mismatch.
		return r.Replay == nil || r.Replay.Mismatched == 0
	}
	if len(r.Generation) != 2 || r.Replay == nil {
		return false
	}
	byID := make(map[string]string, len(r.Evidence))
	for _, item := range r.Evidence {
		if item.StepKey == "" || item.ID == "" || byID[item.ID] != "" {
			return false
		}
		byID[item.ID] = item.StepKey
	}
	counts := make(map[string]GenerationSummary, len(r.Generation))
	for _, g := range r.Generation {
		counts[g.Step] = g
	}
	var generated, exported, compared, replayed bool
	seen := make(map[string]bool, len(r.SampleChain))
	for _, step := range r.SampleChain {
		if step.Step == "" || seen[step.Step] || byID[step.EvidenceID] != step.Step {
			return false
		}
		seen[step.Step] = true
		delete(byID, step.EvidenceID)
		partial := step.Role == "generation" && step.Status == "failed" && step.FailureCode == "generated_partial"
		if !partial && (step.Status != "succeeded" || step.FailureCode != "") {
			return false
		}
		switch step.Role {
		case "generation":
			g := counts[step.Step]
			// The scope gates replay. Only the two JSONL inputs determine row counts.
			if generated || g.Verified <= 0 || g.Verified > g.Requested || partial != (g.Verified < g.Requested) || c.LeftRows != g.Verified {
				return false
			}
			generated = true
		case "export":
			g := counts[step.Step]
			if exported || g.Requested <= 0 || g.Verified != g.Requested || c.RightRows != g.Verified {
				return false
			}
			exported = true
		case "replay":
			replayed = true
		case "comparison":
			if compared {
				return false
			}
			compared = true
		default:
			return false
		}
	}
	return generated && exported && replayed && compared && len(byID) == 0
}

// Re-evaluation reads frozen counts without reconstructing the original rows.
func validSampleCounts(c contract.ComparisonCounts) bool {
	if min(c.Missing, c.Extra, c.Pending, c.LeftInvalid, c.RightInvalid,
		c.LeftDuplicates, c.RightDuplicates, c.LeftExtraRows, c.RightExtraRows) < 0 {
		return false
	}
	if c.FieldCompared < 0 || c.FieldCompared > min(c.LeftRows, c.RightRows) ||
		c.FieldDifferenceKeys < 0 || c.FieldDifferenceKeys > c.FieldCompared ||
		c.FieldDifferenceItems < c.FieldDifferenceKeys || (c.FieldDifferenceKeys == 0 && c.FieldDifferenceItems != 0) {
		return false
	}
	// Without separately reported key issues, every row must be compared.
	if c.Missing == 0 && c.Extra == 0 && c.Pending == 0 && c.LeftInvalid == 0 && c.RightInvalid == 0 &&
		c.LeftDuplicates == 0 && c.RightDuplicates == 0 {
		return c.LeftRows == c.FieldCompared && c.RightRows == c.FieldCompared &&
			c.LeftExtraRows == 0 && c.RightExtraRows == 0
	}
	return true
}

func (c ReplayCounts) nonnegative() bool {
	return min(c.MissingSteps, c.Unknown, c.NotSent, c.Matched, c.Mismatched) >= 0
}

func (c ReplayCounts) completeResponses() bool {
	return c.MissingSteps == 0 && c.Unknown == 0 && c.NotSent == 0 &&
		c.nonnegative() && (c.Matched > 0 || c.Mismatched > 0)
}

// A confirmed HTTP difference survives an incomplete export or sibling timeout.
// The counters are aggregated, so every contributing replay must be verifiable.
func (r Result) hasVerifiedReplayMismatch() bool {
	if r.Replay == nil || !r.Replay.nonnegative() || r.Replay.Mismatched == 0 || len(r.SampleChain) == 0 {
		return false
	}
	byID := make(map[string]EvidenceResult, len(r.Evidence))
	for _, item := range r.Evidence {
		if _, duplicate := byID[item.ID]; duplicate {
			return false
		}
		byID[item.ID] = item
	}
	seen := make(map[string]bool)
	missing, verified := 0, 0
	for _, step := range r.SampleChain {
		if step.Role != "replay" {
			continue
		}
		if step.Step == "" || seen[step.Step] {
			return false
		}
		seen[step.Step] = true
		if step.EvidenceID == "" {
			missing++
			continue
		}
		item := byID[step.EvidenceID]
		if item.StepKey != step.Step || item.Status != "verified" {
			return false
		}
		verified++
	}
	// MissingSteps also counts planned replays without a step_finished event.
	return verified > 0 && missing <= r.Replay.MissingSteps
}
