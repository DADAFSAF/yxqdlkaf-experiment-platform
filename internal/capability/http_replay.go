package capability

import (
	"encoding/json"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

const (
	// HTTPReplayID is the capability declaration for serial replay.
	HTTPReplayID = "traffic.http.replay"
	// HTTPReplayAdapter is the registered replay Adapter.
	HTTPReplayAdapter = "http-traffic-replay"
	// MitmdumpReplayImplementation is the native replay Provider contract.
	MitmdumpReplayImplementation = "mitmdump-replay"
)

// HTTPReplayIntent preserves the execution limits and target for replay.
// Sample is nil only for input that the current Run has not produced yet.
type HTTPReplayIntent struct {
	Endpoint       string        `json:"endpoint"`
	Sample         *contract.Ref `json:"sample,omitempty"`
	MaxEntries     int           `json:"max_entries"`
	TimeoutSeconds int           `json:"timeout_seconds"`
	MaxSampleBytes int64         `json:"max_sample_bytes"`
}

// BuildHTTPReplay materializes the saved capture source and effective controls.
func BuildHTTPReplay(step scenario.Step, endpoint string) (HTTPReplayIntent, error) {
	source, ok := step.Inputs["sample"]
	scope, scoped := step.Inputs["scope"]
	if scoped && (scope.Artifact != nil || scope.Step == "" || scope.Output != "dataset") {
		return HTTPReplayIntent{}, &scenario.FieldError{Field: "inputs.scope", Detail: "replay scope requires the current run's generated dataset"}
	}
	if step.Capability != (contract.Ref{ID: HTTPReplayID, Version: "v1"}) || !ok || len(step.Inputs) > 2 || len(step.Inputs) == 2 && !scoped || endpoint == "" {
		return HTTPReplayIntent{}, errors.New("replay requires one sample slot and a registered target")
	}
	var entries, seconds int
	if json.Unmarshal(step.Parameters["maxEntries"], &entries) != nil || entries < 1 || entries > 1000 ||
		json.Unmarshal(step.Parameters["timeoutSeconds"], &seconds) != nil || seconds < 1 || seconds > 30 {
		return HTTPReplayIntent{}, errors.New("invalid effective replay limits")
	}
	return HTTPReplayIntent{Endpoint: endpoint, Sample: source.Artifact, MaxEntries: entries, TimeoutSeconds: seconds, MaxSampleBytes: HTTPRecordMaxBytes}, nil
}
