package contract

import "regexp"

var taskTraceID = regexp.MustCompile("^[0-9a-f]{32}$")

// ValidTaskTraceID applies the same trace contract to a receipt and a frozen report.
func ValidTaskTraceID(id string) bool {
	return taskTraceID.MatchString(id) && id != "00000000000000000000000000000000"
}

// ValidTaskMetric accepts nonnegative integers exactly representable by the Console.
func ValidTaskMetric(n int64) bool {
	return n >= 0 && n <= 9007199254740991
}

// ComparisonProfile pins the operator-declared conditions for context experiments.
type ComparisonProfile struct {
	Model        string `json:"model_version"`
	Tools        string `json:"tools_version"`
	Environment  string `json:"environment_version"`
	RequireTrace bool   `json:"require_trace,omitempty"`
	ContextField string `json:"context_field"`
}
