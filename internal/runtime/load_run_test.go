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

type archivedWindows []contract.LoadObservation

func (a *archivedWindows) RecordLateLoadWindow(_ context.Context, w contract.LoadObservation) error {
	*a = append(*a, w)
	return nil
}

func TestStandaloneLoadEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"late", nil}, {"duplicate", nil}, {"overlap", errLoadObservation}, {"clean", nil}, {"exact_limit", errLoadLimit}, {"below_limit", nil}, {"empty", errLoadObservation},
		{"wrong_operation", errLoadObservation}, {"uncovered", errLoadObservation}, {"gap", errLoadObservation},
		{"aligned_gap", nil}, {"shifted_gap", errLoadObservation},
		{"corrupt", errLoadObservation}, {"write_failed", errLoadObservation}, {"silent", errLoadObservation},
		{"cancelled", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			controls := capability.LoadControls{WindowMS: 10, StableMS: 20, MaxAgeMS: 2000, StopErrorBPS: 1000, MinStartsPerSecond: 1, IterationsPerSecond: 10, DurationSeconds: 5, MaxVUs: 2}
			if tc.name == "aligned_gap" || tc.name == "shifted_gap" {
				controls.MissingToleranceMS = controls.WindowMS
			}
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
			case "duplicate":
				stream.items <- w
			case "late", "overlap":
				stream.items <- w
				offset := 10 * time.Millisecond
				if tc.name == "overlap" {
					offset = 5 * time.Millisecond
				}
				w.Start, w.End = w.Start.Add(-offset), w.End.Add(-offset)
				w.Failed = w.Responses // cannot trigger a new live stop
			case "gap", "aligned_gap", "shifted_gap":
				first := w
				offset := 20 * time.Millisecond
				if tc.name == "shifted_gap" {
					offset = 15 * time.Millisecond
				}
				first.Start, first.End = w.Start.Add(-offset), w.End.Add(-offset)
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
			var history archivedWindows
			if err := observeLoad(ctx, journal, &history, op, stream); !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
			if (tc.name == "late" || tc.name == "duplicate") && (len(history) != 1 || history[0] != w) {
				t.Fatalf("archive: %v", history)
			}
		})
	}
}

type gapJournal struct {
	TrafficStore
	ExecutionRouter
	windows, requested, collected, ready int
}

func (j *gapJournal) RecordLoadWindow(context.Context, contract.LoadObservation) error {
	j.windows++
	return nil
}
func (j *gapJournal) RecordLoadReady(context.Context, contract.LoadObservation) error {
	j.ready++
	return nil
}
func (j *gapJournal) RecordCollection(context.Context, contract.CollectCall) error {
	j.requested++
	return nil
}
func (j *gapJournal) FinishCollection(context.Context, contract.CollectCall, contract.CollectReceipt) error {
	return nil
}
func (j *gapJournal) Collect(_ context.Context, c contract.CollectCall) (contract.CollectReceipt, error) {
	j.collected++
	count := int64(10)
	o := &contract.Observation{Source: c.Binding.Source.ID, Version: c.Binding.Source.Version, Scope: c.Binding.Scope,
		Run: c.Run, Step: c.Step, Attempt: c.Attempt, Original: c.Original, Start: c.Start, End: c.End, Count: &count}
	return contract.CollectReceipt{ID: c.ID, Request: c.Request, Read: true, Observation: o}, nil
}

func TestPairedLoadGapBeforeCollection(t *testing.T) {
	for _, tc := range []struct {
		name         string
		absent, want int
		independent  bool
	}{
		{"at_limit", 0, 1, true},
		{"over_limit", 1, 0, true},
		{"over_limit_without_reader", 1, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			deadline := now.Add(10 * time.Second)
			gate := testStartGate(t, deadline, func() time.Time { return now })
			defer gate.Close()
			j := new(gapJournal)
			r := TrafficRuntime{Store: j, Dispatch: RecordedDispatch{Ledger: j, Router: j}}
			state := &trafficRunControl{latencyStep: "delay", gate: gate, readyEvents: make(chan stepResult, 1)}
			i := capability.HTTPLoadIntent{Source: contract.Ref{ID: "source", Version: "v1"}, ToolVersion: "1", Method: "GET", Endpoint: "https://fixture.invalid", Metric: "endpoint_request_starts", Curve: "constant-arrival-rate",
				Controls: capability.LoadControls{WindowMS: 500, StableMS: 500, MaxAgeMS: 3000, MissingToleranceMS: 500, StopErrorBPS: 1000, MinStartsPerSecond: 2, IterationsPerSecond: 20, DurationSeconds: 10, MaxVUs: 2}}
			if tc.independent {
				i.Reader = contract.ObservationBinding{Source: contract.Ref{ID: "count", Version: "v1"}, Scope: "test", BudgetMS: 200}
			}
			body, err := json.Marshal(i)
			if err != nil {
				t.Fatal(err)
			}
			op := contract.OperationIntent{RunID: "run", StepKey: "load", AttemptID: "a", OperationID: "o", Action: contract.ActionStart, Payload: body, RecordedAt: now.Add(-2 * time.Second), Deadline: deadline}
			_, origin, err := capability.DecodeLoadStart(op)
			if err != nil {
				t.Fatal(err)
			}
			stream := testLoadStream{items: make(chan contract.LoadObservation, 2), done: make(chan struct{})}
			width := 500 * time.Millisecond
			firstEnd := now.Add(-time.Duration(1+tc.absent) * width)
			stream.items <- contract.LoadObservation{Origin: origin, Start: firstEnd.Add(-width), End: firstEnd, ReceivedAt: firstEnd}
			stream.items <- contract.LoadObservation{Origin: origin, Start: now.Add(-width), End: now, ReceivedAt: now, Covered: true, Starts: 10, Responses: 10}
			// End the stream after the two observations without reporting tool exit.
			close(stream.items)
			err = r.waitLoad(t.Context(), nil, op, stream, state)
			if !errors.Is(err, errLoadObservation) || j.windows != 2 || j.ready != tc.want || len(state.readyEvents) != tc.want || j.requested != tc.want || j.collected != tc.want {
				t.Fatalf("windows=%d requested=%d collected=%d ready=%d events=%d err=%v", j.windows, j.requested, j.collected, j.ready, len(state.readyEvents), err)
			}
		})
	}
}
