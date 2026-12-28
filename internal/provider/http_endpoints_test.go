package provider

import (
	"encoding/json"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestFrozenTrafficEndpoints(t *testing.T) {
	op := func(intent any) contract.OperationIntent {
		data, err := json.Marshal(intent)
		if err != nil {
			t.Fatal(err)
		}
		return contract.OperationIntent{Payload: data}
	}
	for endpoint, ok := range map[string]bool{
		"https://example.invalid:443/orders": true,
		"http://[::1]:8080/":                 true,
		"https://example.invalid:/orders":    false,
		"https://example.invalid:0":          false,
		"http://[::1]:65536/":                false,
	} {
		_, _, recordErr := decodeRecording(op(capability.HTTPRecordingIntent{Endpoint: endpoint, DurationSeconds: 1, MaxBytes: 10}))
		_, replayErr := decodeReplay(op(capability.HTTPReplayIntent{Endpoint: endpoint, Sample: &contract.Ref{ID: "file", Version: "v1"}, MaxEntries: 1, TimeoutSeconds: 1, MaxSampleBytes: 10}))
		if (recordErr == nil) != ok || (replayErr == nil) != ok {
			t.Errorf("endpoint %q: recording=%v replay=%v", endpoint, recordErr, replayErr)
		}
	}
}
