package contract

// ComparisonProfile pins the operator-declared conditions for context experiments.
type ComparisonProfile struct {
	Model        string `json:"model_version"`
	Tools        string `json:"tools_version"`
	Environment  string `json:"environment_version"`
	RequireTrace bool   `json:"require_trace,omitempty"`
	ContextField string `json:"context_field"`
}
