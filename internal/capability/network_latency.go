package capability

import (
	"encoding/json"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

const (
	// LatencyAdapter translates a time-bounded intervention on a registered route.
	LatencyAdapter = "network-latency"
	// ToxiproxyImplementation identifies the network proxy protocol.
	ToxiproxyImplementation = "toxiproxy"
	// ProxyExecutor operates on the registered proxy control channel.
	ProxyExecutor = "proxy-http"
)

// NetworkLatencyRef identifies the response latency contract.
var NetworkLatencyRef = contract.Ref{ID: "fault.network.latency", Version: "v1"}

// LatencyIntent pins the upstream load dependency and the observation policy.
// The operation-specific rule name can only be allocated after admission.
type LatencyIntent struct {
	LoadStep          string       `json:"load_step"`
	LatencyMS         int64        `json:"latency_ms"`
	DurationSeconds   int64        `json:"duration_seconds"`
	RecoveryMS        int64        `json:"recovery_ms"`
	ObservationSource contract.Ref `json:"observation_source"`
	Route             ProxyRoute   `json:"route"`
}

// ProxyRoute is shared by the intervention and its original-rule cleanup.
type ProxyRoute struct {
	Instance    contract.Ref `json:"instance"`
	ProxyName   string       `json:"proxy_name"`
	Direction   string       `json:"direction"`
	ToolVersion string       `json:"tool_version"`
	ResetScope  contract.Ref `json:"reset_scope"`
}

// BuildNetworkLatency requires continued operation, not just a past readiness event.
func BuildNetworkLatency(step scenario.Step, maxLatency, maxDuration int64) (LatencyIntent, error) {
	var intent LatencyIntent
	invalid := func(field, detail string) (LatencyIntent, error) {
		return LatencyIntent{}, &scenario.FieldError{Field: field, Detail: detail}
	}
	if len(step.Inputs) != 0 {
		return invalid("inputs", "latency uses a live dependency, not an artifact")
	}
	if step.StopAfter != nil {
		return invalid("stop_after", "latency duration and rollback are bounded by the frozen plan")
	}
	intent.LoadStep = latencySource(step.Dependencies)
	if intent.LoadStep == "" {
		return invalid("dependencies", "latency requires while_running on its load step")
	}
	if json.Unmarshal(step.Parameters["latencyMs"], &intent.LatencyMS) != nil || intent.LatencyMS < 1 || intent.LatencyMS > maxLatency {
		return invalid("parameters.latencyMs", "delay exceeds the registered path limit")
	}
	if json.Unmarshal(step.Parameters["durationSeconds"], &intent.DurationSeconds) != nil || intent.DurationSeconds < 1 || intent.DurationSeconds > maxDuration {
		return invalid("parameters.durationSeconds", "intervention exceeds the registered duration")
	}
	if json.Unmarshal(step.Parameters["recoveryMs"], &intent.RecoveryMS) != nil || intent.RecoveryMS < 1 {
		return invalid("parameters.recoveryMs", "a recovery interval is required")
	}
	return intent, nil
}

func latencySource(deps []scenario.Dependency) string {
	var live, ready string
	for _, d := range deps {
		if d.Step == "" {
			return ""
		}
		switch {
		case d.Gate == scenario.WhileRunning && live == "":
			live = d.Step
		case d.Gate == scenario.WhenReady && ready == "":
			ready = d.Step
		default:
			return ""
		}
	}
	if ready != "" && ready != live {
		return ""
	}
	return live
}
