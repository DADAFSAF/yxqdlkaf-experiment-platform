package capability

import (
	"encoding/json"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

const (
	HarnessTaskID   = contract.RetiredHarnessTask
	HarnessAdapter  = "harness-check"
	HarnessProvider = contract.RetiredHarnessProvider
	HarnessExecutor = contract.RetiredHarnessExecutor
)

// HarnessTaskRef is the capability version for an original Harness task.
var HarnessTaskRef = contract.Ref{ID: HarnessTaskID, Version: "v1"}

// HarnessTaskIntent contains the frozen, registered profile and request fields.
type HarnessTaskIntent struct {
	ProfileRef string                     `json:"profile_ref"`
	Mode       string                     `json:"execution_mode"`
	Input      map[string]json.RawMessage `json:"input,omitempty"`
	Budget     map[string]int             `json:"budget,omitempty"`
}

// ValidHarnessBudget checks the service-wide bounds. Harness enforces the
// narrower ceilings of the selected profile when admitting the task.
func ValidHarnessBudget(mode string, budget map[string]int) bool {
	calls := budget["model_calls"]
	if !(mode == "check" && calls == 0 || mode == "investigate" && calls > 0) {
		return false
	}
	for name, amount := range budget {
		switch name {
		case "model_calls":
			if amount > 32 {
				return false
			}
		case "tool_calls":
			if amount < 1 || amount > 48 {
				return false
			}
		case "execution_seconds":
			if amount < 1 || amount > 900 {
				return false
			}
		case "queue_seconds":
			if amount < 1 || amount > 3600 {
				return false
			}
		default:
			return false
		}
	}
	return true
}
