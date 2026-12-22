package evaluation

import (
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// RecordCheck keeps the reference rule and its decision alongside the original
// observation. The Worker never reads live profiles or reruns the Agent.
type RecordCheck struct {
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
	for i := range r.Assertions {
		check := &r.Assertions[i]
		task, bindingIssue := originalObservation(tasks[check.Step], check.AttemptID)
		check.assess(task)
		if check.Reason == "missing_output" && bindingIssue != "" {
			check.Reason = bindingIssue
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
	c.TaskID, c.Missing = task.TaskID, nil
	c.Status, c.Reason = "unverified", "missing_output"
	if !c.Rule.Valid() {
		c.Status, c.Reason = "evaluation_error", "invalid_frozen_rule"
		return
	}
	if c.UnavailableReason != "" {
		c.Reason = c.UnavailableReason
		return
	}
	if task.TaskID == "" || task.Step != c.Step || task.Facts == nil || task.Facts.Records == nil {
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
