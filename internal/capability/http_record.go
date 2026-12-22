// Package capability holds tool-independent capability intent construction.
package capability

import (
	"encoding/json"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

const (
	// HTTPRecordID is the catalog ID of HTTP recording.
	HTTPRecordID = "traffic.http.record"
	// HTTPRecordAdapter is the registered Adapter implementation.
	HTTPRecordAdapter = "http-traffic-record"
	// MitmdumpImplementation is the registered process Provider.
	MitmdumpImplementation = "mitmdump"
	// NativeExecutor is the registered local process Executor.
	NativeExecutor = "local-process"
	// HTTPRecordMaxBytes is the default published flow size ceiling.
	HTTPRecordMaxBytes = 100_000_000
)

// HTTPRecordingIntent specifies the verified target and recording limits for a single operation.
type HTTPRecordingIntent struct {
	Endpoint        string `json:"endpoint"`
	DurationSeconds int64  `json:"duration_seconds"`
	MaxBytes        int64  `json:"max_bytes"`
}

// BuildHTTPRecording materializes the resolved values into the versioned recording intent.
func BuildHTTPRecording(step scenario.Step, endpoint string, limit int64) (HTTPRecordingIntent, error) {
	if step.Capability != (contract.Ref{ID: HTTPRecordID, Version: "v1"}) || endpoint == "" || limit <= 0 || limit > HTTPRecordMaxBytes {
		return HTTPRecordingIntent{}, errors.New("recording requires the registered v1 capability, endpoint and valid size ceiling")
	}
	var seconds int64
	if err := json.Unmarshal(step.Parameters["durationSeconds"], &seconds); err != nil || seconds <= 0 || seconds > 300 {
		return HTTPRecordingIntent{}, errors.New("recording duration must be an integer from 1 to 300 seconds")
	}
	if len(step.Inputs) > 0 {
		return HTTPRecordingIntent{}, errors.New("HTTP recording does not accept input artifacts")
	}
	return HTTPRecordingIntent{Endpoint: endpoint, DurationSeconds: seconds, MaxBytes: limit}, nil
}
