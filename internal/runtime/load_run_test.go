package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type testLoadStream struct {
	items chan contract.LoadObservation
	done  chan struct{}
	err   error
}

func (s testLoadStream) Windows() <-chan contract.LoadObservation { return s.items }
func (s testLoadStream) Done() <-chan struct{}                    { return s.done }
func (s testLoadStream) Err() error                               { return s.err }

func TestStandaloneLoadEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"clean", nil}, {"exact_limit", errLoadLimit}, {"below_limit", nil}, {"empty", errLoadObservation},
		{"wrong_operation", errLoadObservation}, {"uncovered", errLoadObservation}, {"gap", errLoadObservation},
		{"corrupt", errLoadObservation}, {"write_failed", errLoadObservation}, {"silent", errLoadObservation},
		{"cancelled", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			controls := capability.LoadControls{WindowMS: 10, StableMS: 20, MaxAgeMS: 2000, StopErrorBPS: 1000, MinStartsPerSecond: 1, IterationsPerSecond: 10, DurationSeconds: 5, MaxVUs: 2}
			if tc.name == "silent" {
				controls.MaxAgeMS = 10
			}
			payload, err := json.Marshal(capability.HTTPLoadIntent{Source: contract.Ref{ID: "meter", Version: "v1"}, ToolVersion: "1", Method: "POST", Endpoint: "http://fixture.invalid", Metric: "endpoint_request_starts", Curve: "constant-arrival-rate", Controls: controls})
			if err != nil {
				t.Fatal(err)
			}
			op := contract.OperationIntent{RunID: "r", StepKey: "s", AttemptID: "a", OperationID: "op", Action: contract.ActionStart, Payload: payload, RecordedAt: now.Add(-time.Second), Deadline: now.Add(time.Second)}
			_, origin, err := capability.DecodeLoadStart(op)
			if err != nil {
				t.Fatal(err)
			}
			stream := testLoadStream{items: make(chan contract.LoadObservation, 2), done: make(chan struct{})}
			journal := &loadTestJournal{}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			w := contract.LoadObservation{Origin: origin, Start: now.Add(-10 * time.Millisecond), End: now, ReceivedAt: now, Starts: 10, Responses: 10, Covered: true}
			switch tc.name {
			case "exact_limit":
				w.Failed = 1
			case "below_limit":
				w.Failed = 1
				w.Responses = 11
			case "wrong_operation":
				w.Origin.OperationID = "other"
			case "uncovered":
				w.Covered = false
			case "gap":
				first := w
				first.Start, first.End = w.Start.Add(-20*time.Millisecond), w.End.Add(-20*time.Millisecond)
				stream.items <- first
			case "corrupt":
				stream.err = errors.New("broken pipe")
			case "write_failed":
				journal.err = errors.New("commit failed")
			case "cancelled":
				cancel()
			}
			if tc.name != "silent" && tc.name != "cancelled" {
				if tc.name != "empty" {
					stream.items <- w
				}
				close(stream.done)
			}
			if err := observeLoad(ctx, journal, op, stream); !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
		})
	}
}
