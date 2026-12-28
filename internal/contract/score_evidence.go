package contract

// ScoreEvidence is the redacted output snapshot, never a reference to a live workspace.
type ScoreEvidence struct {
	Run     string         `json:"run_id"`
	Step    string         `json:"step_key"`
	Attempt string         `json:"attempt_id"`
	Task    string         `json:"task_id"`
	Records RecordEvidence `json:"records"`
}
