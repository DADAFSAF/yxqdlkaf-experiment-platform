package config

import "github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"

// TaskModel describes an opt-in result and budget contract on a generic HTTP route.
type TaskModel struct {
	// SimulatedCost excludes this target's reported price, including zero.
	// Omitting it preserves the route digest of existing registrations.
	SimulatedCost bool                       `json:"simulated_cost,omitempty"`
	ScoreInput    bool                       `json:"score_input,omitempty"`
	Calls         int64                      `json:"model_calls"`
	InputFields   map[string]string          `json:"input_fields"`
	Comparison    contract.ComparisonProfile `json:"comparison"`
	Assertion     contract.RecordAssertion   `json:"record_assertion"`
}

// HTTPTask is an operator-owned async API contract, never supplied by a scenario.
type HTTPTask struct {
	Model         *TaskModel `json:"model,omitempty"`
	Readiness     string     `json:"readiness,omitempty"`
	InstanceID    string     `json:"instance_id,omitempty"`
	Lookup        string     `json:"lookup,omitempty"`
	CredentialEnv string     `json:"credential_env,omitempty"`
	InspectMethod string     `json:"inspect_method,omitempty"`
	Registration
	ProjectID string `json:"project_id"`
	Origin    string `json:"origin"`
	Start     string `json:"start"`
	Inspect   string `json:"inspect"`
	// Omit Stop and StopMethod together for tasks with read-only control.
	Stop       string            `json:"stop"`
	StopMethod string            `json:"stop_method"`
	RequestKey string            `json:"request_key"`
	TimeoutKey string            `json:"timeout_key"`
	Arguments  map[string]string `json:"arguments,omitempty"`
	Handle     string            `json:"handle"`
	Status     string            `json:"status"`
	States     map[string]string `json:"states"`
	Released   string            `json:"released"`
	Evidence   map[string]string `json:"evidence,omitempty"`
}
