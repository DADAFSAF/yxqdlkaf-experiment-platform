package config

import "github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"

// HarnessSettings identifies a deployment-owned Harness service and its profiles.
// TokenFile is consumed at execution time and never participates in a frozen plan.
type HarnessSettings struct {
	HTTPSlots ExecutorSlots `json:"http_slots,omitempty"`
	Registration
	BaseURL   string          `json:"base_url"`
	TokenFile string          `json:"token_file"`
	Targets   []HarnessTarget `json:"targets"`
}

// HarnessTarget binds a project to one published profile and allowed input fields.
type HarnessTarget struct {
	Readiness       string                      `json:"readiness,omitempty"`
	Comparison      *contract.ComparisonProfile `json:"comparison,omitempty"`
	RecordAssertion *contract.RecordAssertion   `json:"record_assertion,omitempty"`
	Registration
	ProjectID     string            `json:"project_id"`
	ProfileRef    string            `json:"profile_ref"`
	ExecutionMode string            `json:"execution_mode,omitempty"`
	InputFields   map[string]string `json:"input_fields,omitempty"`
	InputKeys     []string          `json:"input_keys"`
	Budget        map[string]int    `json:"budget,omitempty"`
}
