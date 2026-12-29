package capability

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

const (
	// HTTPLoadAdapter translates effective HTTP load parameters into a frozen intent.
	HTTPLoadAdapter = "http-load"
	// K6Implementation identifies the declared k6 protocol.
	K6Implementation = "k6"
)

// HTTPLoadRef identifies the constant-arrival-rate HTTP contract.
var HTTPLoadRef = contract.Ref{ID: "load.http", Version: "v1"}

// HTTPLoadIntent distinguishes scheduled iterations from actual request starts.
// The endpoint is private. Script and sample contents are pinned by digest.
type HTTPLoadIntent struct {
	DatasetStep  string                      `json:"dataset_step,omitempty"`
	Reader       contract.ObservationBinding `json:"observation_reader,omitzero"`
	Script       contract.Ref                `json:"script,omitzero"`
	Template     contract.Ref                `json:"template,omitzero"`
	Sample       contract.Ref                `json:"sample"`
	Source       contract.Ref                `json:"observation_source"`
	ToolVersion  string                      `json:"tool_version"`
	Method       string                      `json:"method"`
	Endpoint     string                      `json:"endpoint"`
	SampleSHA256 string                      `json:"sample_sha256"`
	Curve        string                      `json:"curve"`
	Metric       string                      `json:"metric"`
	Controls     LoadControls                `json:"controls"`
}

// LoadControls comes exclusively from resolved, schema-validated parameters.
type LoadControls struct {
	IterationsPerSecond int64 `json:"iterationsPerSecond"`
	DurationSeconds     int64 `json:"durationSeconds"`
	MaxVUs              int64 `json:"maxVUs"`
	WindowMS            int64 `json:"windowMs"`
	StableMS            int64 `json:"stableMs"`
	MaxAgeMS            int64 `json:"maxAgeMs"`
	MissingToleranceMS  int64 `json:"missingToleranceMs"`
	MinStartsPerSecond  int64 `json:"minStartsPerSecond"`
	MaxDroppedPerWindow int64 `json:"maxDroppedPerWindow"`
	StopErrorBPS        int64 `json:"stopErrorBps"`
	MinSuccessBPS       int64 `json:"minSuccessBps"`
	MaxP95MS            int64 `json:"maxP95Ms"`
	IncludeTimeouts     bool  `json:"includeTimeouts"`
}

// BuildHTTPLoad checks constraints spanning the input slot and multiple parameters.
// Rate limits on iterations and on endpoint requests have different units.
func BuildHTTPLoad(step scenario.Step, sample contract.Ref, digest, method, endpoint string) (HTTPLoadIntent, error) {
	source := step.Inputs["sample"]
	if step.Capability != HTTPLoadRef || source.Artifact == nil || *source.Artifact != sample || source.Step != "" || source.Output != "" {
		return HTTPLoadIntent{}, &scenario.FieldError{Field: "inputs.sample", Detail: "load requires the exact registered sample version"}
	}
	script, template, err := ProjectInputs(step)
	if err != nil {
		return HTTPLoadIntent{}, err
	}
	var c LoadControls
	data, err := json.Marshal(step.Parameters)
	if err != nil || json.Unmarshal(data, &c) != nil {
		return HTTPLoadIntent{}, &scenario.FieldError{Field: "parameters", Detail: "invalid load controls"}
	}
	if c.WindowMS <= 0 || c.StableMS < c.WindowMS || c.StableMS%c.WindowMS != 0 || c.StableMS > c.DurationSeconds*1000 {
		return HTTPLoadIntent{}, &scenario.FieldError{Field: "parameters.stableMs", Detail: "stability requires whole sampling windows within the load duration"}
	}
	return HTTPLoadIntent{Script: script, Template: template, DatasetStep: step.Inputs["dataset"].Step, Sample: sample, Method: method, Endpoint: endpoint, SampleSHA256: digest,
		Curve: "constant-arrival-rate", Metric: "endpoint_request_starts", Controls: c}, nil
}

// DecodeLoadStart rechecks the frozen measurement contract on both sides of
// dispatch. IDs come from the original operation, never from a tool log.
func DecodeLoadStart(op contract.OperationIntent) (HTTPLoadIntent, contract.LoadOrigin, error) {
	var i HTTPLoadIntent
	if err := json.Unmarshal(op.Payload, &i); err != nil {
		return i, contract.LoadOrigin{}, err
	}
	c := i.Controls
	if (i.Script != (contract.Ref{}) && !i.Script.Valid()) || (i.Template != (contract.Ref{}) && !i.Template.Valid()) || op.RunID == "" || op.StepKey == "" || op.AttemptID == "" || op.OperationID == "" || op.Action != contract.ActionStart ||
		!i.Source.Valid() || i.Method == "" || i.Endpoint == "" || i.ToolVersion == "" || i.Metric != "endpoint_request_starts" || i.Curve != "constant-arrival-rate" ||
		c.WindowMS <= 0 || c.StableMS < c.WindowMS || c.StableMS%c.WindowMS != 0 || c.MaxAgeMS <= 0 ||
		c.MinStartsPerSecond <= 0 || c.MaxDroppedPerWindow < 0 || c.IterationsPerSecond <= 0 || c.MaxVUs <= 0 || c.DurationSeconds <= 0 ||
		c.StopErrorBPS < 1 || c.StopErrorBPS > 10000 || c.MissingToleranceMS < 0 || c.MissingToleranceMS > math.MaxInt32 ||
		c.MaxAgeMS > math.MaxInt32 || c.MinStartsPerSecond > math.MaxInt32 || c.StableMS > math.MaxInt32 || c.DurationSeconds > math.MaxInt32 || c.StableMS > c.DurationSeconds*1000 {
		return i, contract.LoadOrigin{}, errors.New("incomplete load measurement contract")
	}
	return i, contract.LoadOrigin{RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, OperationID: op.OperationID, Source: i.Source, Method: i.Method, Endpoint: i.Endpoint, Metric: i.Metric}, nil
}

// ValidLoadCounts checks counter consistency before calculating error rates.
func ValidLoadCounts(w contract.LoadObservation) bool {
	return w.Starts >= 0 && w.Dropped >= 0 && w.Failed >= 0 && w.Responses >= w.Failed && w.Responses <= 1<<31-1
}

// LoadLimitReached applies the same threshold to live and persisted observations.
// No completed responses means the error rate is unknown.
func LoadLimitReached(w contract.LoadObservation, threshold int64) bool {
	return w.Covered && w.Responses > 0 && w.Failed*10000 >= w.Responses*threshold
}

// MinimumWindowStarts rounds up fractional request counts for a whole sample.
func (c LoadControls) MinimumWindowStarts() int64 {
	return (c.MinStartsPerSecond*c.WindowMS + 999) / 1000
}

// MatchesTemplate checks the complete effective k6 controls, including false and zero.
func (i HTTPLoadIntent) MatchesTemplate(data []byte) bool {
	body, err := json.Marshal(i.Controls)
	var got, want map[string]json.RawMessage
	if err != nil || json.Unmarshal(body, &want) != nil || json.Unmarshal(data, &got) != nil || len(got) != len(want) {
		return false
	}
	for name, value := range want {
		if !bytes.Equal(got[name], value) {
			return false
		}
	}
	return true
}
