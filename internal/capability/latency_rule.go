package capability

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

const (
	ProxyRulePresent    = "proxy_rule_present"
	ProxyRuleAbsent     = "proxy_rule_absent"
	ProxyDeleteAccepted = "proxy_delete_accepted"
)

// LatencyRule derives the same address before dispatch and after an unknown
// creation. Its readable delay is also covered by the operation digest.
func LatencyRule(call contract.ExecutionCall, ms int64) string {
	key, _ := json.Marshal([]string{call.RunID, call.StepKey, call.AttemptID, call.OperationID, call.BindingDigest, fmt.Sprint(ms)})
	return fmt.Sprintf("pg-%d-%x", ms, sha256.Sum256(key))
}
