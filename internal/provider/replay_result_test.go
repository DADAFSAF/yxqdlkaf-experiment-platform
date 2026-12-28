package provider

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

type replayResultFixture struct {
	body      string
	published bool
}

func (f *replayResultFixture) OpenOutput(context.Context, executor.ProcessRef, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(f.body)), nil
}
func (f *replayResultFixture) Publish(context.Context, artifact.PublicationSpec, io.Reader, int64) (artifact.Record, error) {
	f.published = true
	return artifact.Record{}, nil
}

func TestReplayResultScope(t *testing.T) {
	op := contract.OperationIntent{RunID: "r", AttemptID: "a", OperationID: "o", Payload: []byte(`{"endpoint":"http://fixture.invalid/read","sample":{"id":"sample","version":"v1"},"max_entries":2,"timeout_seconds":1,"max_sample_bytes":4096}`)}
	ref := executor.ProcessRef{Handle: "h", RunID: "r", AttemptID: "a", OperationID: "o"}
	for _, field := range []string{"run", "attempt", "operation"} {
		t.Run("empty_"+field, func(t *testing.T) {
			incomplete, empty := op, ref
			switch field {
			case "run":
				incomplete.RunID, empty.RunID = "", ""
			case "attempt":
				incomplete.AttemptID, empty.AttemptID = "", ""
			case "operation":
				incomplete.OperationID, empty.OperationID = "", ""
			}
			f := &replayResultFixture{body: `{"reason":"invalid_sample","entries":[]}`}
			if _, _, err := (ReplayCollector{Executor: f, Artifacts: f}).Collect(t.Context(), incomplete, empty); err == nil || f.published {
				t.Fatal("empty identity accepted")
			}
		})
	}
	const success = `{"reason":"finished","entries":[{"position":1,"expected_status":204,"state":"responded","status":204}]}`
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"response", success, true},
		{"unknown_tail", `{"reason":"request_outcome_unknown","entries":[{"position":1,"expected_status":204,"state":"unknown"},{"position":2,"expected_status":204,"state":"not_sent"}]}`, true},
		{"bad_sample", `{"reason":"invalid_sample","entries":[]}`, true},
		{"no_entries", `{"reason":"invalid_sample"}`, false},
		{"null_entries", `{"reason":"invalid_sample","entries":null}`, false},
		{"duplicate_reason", strings.Replace(success, `"reason"`, `"reason":"request_outcome_unknown","reason"`, 1), false},
		{"duplicate_position", strings.Replace(success, `"position"`, `"position":2,"position"`, 1), false},
		{"alias", strings.Replace(success, `"state"`, `"STATE":"unknown","state"`, 1), false},
		{"duplicate_status", strings.Replace(success, `"status"`, `"status":503,"status"`, 1), false},
		{"null_status", `{"reason":"request_outcome_unknown","entries":[{"position":1,"expected_status":204,"state":"unknown","status":null}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &replayResultFixture{body: tc.body}
			_, _, err := (ReplayCollector{Executor: f, Artifacts: f}).Collect(t.Context(), op, ref)
			if f.published != tc.valid || tc.valid && err != nil || !tc.valid && !errors.Is(err, ErrInvalidReplayResult) {
				t.Fatalf("published=%v err=%v", f.published, err)
			}
		})
	}
}
