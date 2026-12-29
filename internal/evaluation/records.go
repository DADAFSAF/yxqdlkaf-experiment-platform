package evaluation

import (
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// RecordCheck keeps the reference rule and its decision alongside the original
// observation. The Worker never reads live profiles or reruns the Agent.
type RecordCheck struct {
	ScoreFor          string                   `json:"score_for,omitempty"`
	ScoredBy          string                   `json:"scored_by,omitempty"`
	SourceAttempt     string                   `json:"source_attempt,omitempty"`
	SourceDigest      string                   `json:"source_digest,omitempty"`
	OperationID       string                   `json:"task_id,omitempty"`
	UnavailableReason string                   `json:"unavailable_reason,omitempty"`
	Step              string                   `json:"step_key"`
	AttemptID         string                   `json:"attempt_id,omitempty"`
	Rule              contract.RecordAssertion `json:"rule"`
	TaskID            string                   `json:"harness_run_id,omitempty"`
	Status            string                   `json:"status,omitempty"`
	Reason            string                   `json:"reason,omitempty"`
	Missing           []string                 `json:"missing,omitempty"`
}

func (r *Result) evaluateRecords() (Dimension, Dimension) {
	effect := Dimension{Name: "effect", Status: "passed", Reason: "required_records_present"}
	evidence := Dimension{Name: "evidence", Status: "passed", Reason: "record_outputs_verified"}
	tasks := observationsByStep(r.Remote)
	scores := map[string]*RecordCheck{}
	handles, attempts := map[string]int{}, map[string]int{}
	for _, observations := range r.observationsForAssertions() {
		for _, task := range observations {
			if id := task.RemoteID(); id != "" {
				handles[id]++
			}
			if task.AttemptID != "" {
				attempts[task.AttemptID]++
			}
		}
	}
	for i := range r.Assertions {
		check := &r.Assertions[i]
		task, bindingIssue := originalObservation(tasks[check.Step], check.AttemptID)
		check.ScoredBy = ""
		check.assess(task)
		if check.Reason == "missing_output" && bindingIssue != "" {
			check.Reason = bindingIssue
		}
		if check.ScoreFor != "" {
			if check.UnavailableReason == "scoring_call_failed" || task.RemoteID() != "" && (task.Status != "succeeded" || task.LocalErrorCode != "" || check.Reason == "invalid_format") {
				check.Status, check.Reason = "evaluation_error", "scoring_call_failed"
			}
			if handles[task.RemoteID()] > 1 || attempts[task.AttemptID] > 1 {
				check.Status, check.Reason = "unverified", "reused_scoring_execution"
			}
			if _, exists := scores[check.ScoreFor]; exists {
				scores[check.ScoreFor] = nil
			} else {
				scores[check.ScoreFor] = check
			}
		}
	}
	for i := range r.Assertions {
		check := &r.Assertions[i]
		// A scorer can judge an available output only. Keep the source's
		// own diagnostic when its evidence could not be used for scoring.
		if score, required := scores[check.Step]; required && check.canScoreOutput() {
			task, issue := originalObservation(tasks[check.Step], check.AttemptID)
			check.Missing = nil
			check.Status, check.Reason = "unverified", "scoring_evidence_missing"
			if score != nil {
				check.ScoredBy = score.Step
				if score.Reason == "reused_scoring_execution" {
					check.Status, check.Reason = score.Status, score.Reason
				} else if score.Status == "evaluation_error" && matchesScoringInput(score, check, task, issue) {
					check.Status, check.Reason = score.Status, score.Reason
				} else if matchesScoringInput(score, check, task, issue) && score.AttemptID != "" && score.AttemptID != check.AttemptID && score.OperationID != "" && score.OperationID != task.RemoteID() {
					check.Status, check.Reason = score.Status, score.Reason
				}
			}
		}
		// Only the bound source contributes a verdict. A detached scorer
		// cannot fail the Run on the strength of unrelated records.
		if check.ScoreFor != "" {
			continue
		}
		switch check.Status {
		case "failed":
			effect.Status, effect.Reason = "failed", "record_assertion_failed"
		case "unverified", "evaluation_error":
			if check.Status == "unverified" {
				evidence.Status, evidence.Reason = "unverified", "record_evidence_incomplete"
			}
			if effect.Status != "failed" {
				effect.Status, effect.Reason = "unverified", check.Reason
			}
		}
	}
	return effect, evidence
}

func (c RecordCheck) canScoreOutput() bool {
	return c.Status == "passed" || c.Status == "failed" && c.Reason != "invalid_format"
}

func matchesScoringInput(score, source *RecordCheck, task RemoteObservation, issue string) bool {
	return issue == "" && task.Status == "succeeded" && task.LocalErrorCode == "" &&
		task.Facts != nil && task.Facts.Records != nil && task.Facts.Records.Status == "available" &&
		score.SourceDigest != "" && score.SourceDigest == task.Facts.Records.Digest &&
		source.AttemptID != "" && score.SourceAttempt == source.AttemptID
}

// MatchesAttempt checks a remote observation against its enclosing step event.
// Older observations inherit a missing attempt ID from that event only.
func (task RemoteObservation) MatchesAttempt(step, attempt string) bool {
	return step != "" && task.Step == step && attempt != "" &&
		(task.AttemptID == "" || task.AttemptID == attempt) &&
		(task.TaskID == "") != (task.OperationID == "")
}

// RemoteID is the original task handle for either wire contract.
func (task RemoteObservation) RemoteID() string {
	if task.OperationID != "" {
		return task.OperationID
	}
	return task.TaskID
}

// Only observations compatible with a pinned assertion may claim an
// execution identity. Keep the one-observation fallback for legacy reports.
func (r *Result) observationsForAssertions() map[string][]RemoteObservation {
	tasks := observationsByStep(r.Remote)
	pinned := make(map[string]string)
	for _, check := range r.Assertions {
		if attempt, known := pinned[check.Step]; known && attempt != check.AttemptID {
			pinned[check.Step] = ""
		} else {
			pinned[check.Step] = check.AttemptID
		}
	}
	for step, attempt := range pinned {
		if attempt == "" {
			continue
		}
		var current []RemoteObservation
		for _, task := range tasks[step] {
			if task.AttemptID == attempt {
				current = append(current, task)
			}
		}
		if observations := tasks[step]; len(observations) != 1 || observations[0].AttemptID != "" {
			tasks[step] = current
		}
	}
	return tasks
}

func observationsByStep(tasks []RemoteObservation) map[string][]RemoteObservation {
	grouped := make(map[string][]RemoteObservation, len(tasks))
	for _, task := range tasks {
		grouped[task.Step] = append(grouped[task.Step], task)
	}
	return grouped
}

func originalObservation(tasks []RemoteObservation, attempt string) (RemoteObservation, string) {
	if len(tasks) == 0 {
		return RemoteObservation{}, ""
	}
	if len(tasks) == 1 && (attempt == "" || tasks[0].AttemptID == "") {
		return tasks[0], ""
	}
	var match RemoteObservation
	matched := false
	for _, task := range tasks {
		if attempt == "" || task.AttemptID != attempt {
			continue
		}
		if matched {
			return RemoteObservation{}, "ambiguous_attempt"
		}
		match, matched = task, true
	}
	if !matched {
		return RemoteObservation{}, "attempt_mismatch"
	}
	return match, ""
}

func (c *RecordCheck) assess(task RemoteObservation) {
	c.TaskID, c.OperationID, c.Missing = task.TaskID, task.OperationID, nil
	c.Status, c.Reason = "unverified", "missing_output"
	if !c.Rule.Valid() {
		c.Status, c.Reason = "evaluation_error", "invalid_frozen_rule"
		return
	}
	if c.UnavailableReason != "" {
		c.Reason = c.UnavailableReason
		return
	}
	if task.RemoteID() == "" || task.Step != c.Step || task.Facts == nil || task.Facts.Records == nil {
		return
	}
	output := task.Facts.Records
	switch output.Status {
	case "invalid_format":
		if output.Digest != "" {
			c.Status, c.Reason = "failed", "invalid_format"
		}
		return
	case "available":
		if output.Digest == "" {
			return
		}
	default:
		c.Reason = output.Status
		return
	}
	expected := make([]string, len(c.Rule.Required))
	for i, name := range c.Rule.Required {
		expected[i] = contract.RecordDigest([]byte(name))
		if !slices.Contains(output.Fingerprints, expected[i]) {
			c.Missing = append(c.Missing, name)
		}
	}
	if len(c.Missing) > 0 {
		c.Status, c.Reason = "failed", "missing_required_records"
		return
	}
	if c.Rule.Version == contract.ExactSequenceV1 {
		if !slices.Equal(output.Fingerprints, expected) {
			c.Status, c.Reason = "failed", "record_sequence_mismatch"
			return
		}
		c.Status, c.Reason = "passed", "record_sequence_matched"
		return
	}
	c.Status, c.Reason = "passed", "required_records_present"
}
