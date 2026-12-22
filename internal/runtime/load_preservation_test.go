package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

type loadSummaryLedger struct {
	TrafficStore
	mode   string
	writes int
}

func (s *loadSummaryLedger) RecordLoadPublication(context.Context, contract.OperationIntent, artifact.Record) error {
	s.writes++
	if s.mode == "unknown" && s.writes == 1 || s.mode == "unresolved" {
		return persistence.ErrExecutionWriteUnknown
	}
	return nil
}
func (s *loadSummaryLedger) OriginalLoadSummary(context.Context, contract.RecoveryAttempt) (artifact.Record, bool, error) {
	panic("unexpected recovery")
}

type loadPublication struct {
	artifact.LifecycleIndex
	artifact.Record
	lifecycle *artifact.Lifecycle
	mode      string
	releases  int
}

func (s *loadPublication) Lookup(context.Context, artifact.PublicationIdentity) (artifact.Record, error) {
	return artifact.Record{}, artifact.ErrNotIndexed
}
func (s *loadPublication) Create(_ context.Context, record artifact.Record) (artifact.Record, error) {
	record.Ref = contract.Ref{ID: "file", Version: "1"}
	s.Record = record
	return record, nil
}
func (s *loadPublication) FindLifecycle(context.Context, contract.Ref) (artifact.LifecycleRecord, error) {
	r := s.Record
	switch s.mode {
	case "attempt":
		r.Identity.AttemptID = "other"
	case "slot":
		r.Identity.OutputSlot = "other"
	case "version":
		r.Ref.Version = "2"
	case "digest":
		r.Body.SHA256 = strings.Repeat("a", 64)
	}
	return artifact.LifecycleRecord{Record: r, State: artifact.Available}, nil
}
func (s *loadPublication) OpenOutput(context.Context, executor.ProcessRef, string) (io.ReadCloser, error) {
	raw := `{"operation_id":"op","iterations":6,"starts":4,"include_timeouts":false}`
	if s.mode == "partial" {
		raw = raw[:20]
	}
	return io.NopCloser(strings.NewReader(raw)), nil
}
func (s *loadPublication) ReleaseOutputs(executor.ProcessRef) error {
	s.releases++
	if err := s.lifecycle.Cleanup(context.Background(), s.Ref); !errors.Is(err, artifact.ErrArtifactInUse) {
		return errors.New("artifact protection ended before workspace release")
	}
	return nil
}
func TestLoadSummaryPreservation(t *testing.T) {
	for _, mode := range []string{"verified", "unknown", "unresolved", "partial", "attempt", "slot", "version", "digest", "missing body"} {
		t.Run(mode, func(t *testing.T) {
			store, err := artifact.OpenLocalStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			s := &loadPublication{mode: mode}
			publisher, err := artifact.NewPublisher(store, s)
			if err != nil {
				t.Fatal(err)
			}
			reader := publisher
			if mode == "missing body" {
				empty, err := artifact.OpenLocalStore(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				defer empty.Close()
				reader, err = artifact.NewPublisher(empty, s)
				if err != nil {
					t.Fatal(err)
				}
			}
			s.lifecycle, err = artifact.NewLifecycle(reader, s)
			if err != nil {
				t.Fatal(err)
			}
			ledger := &loadSummaryLedger{mode: mode}
			rt := TrafficRuntime{Store: ledger, Lifecycle: s.lifecycle, LoadCollector: provider.K6Collector{Executor: s, Artifacts: publisher}}
			i := capability.HTTPLoadIntent{Source: contract.Ref{ID: "source", Version: "1"}, ToolVersion: "v1", Method: "GET", Endpoint: "https://fixture.invalid/path", Metric: "endpoint_request_starts", Curve: "constant-arrival-rate", Controls: capability.LoadControls{WindowMS: 500, StableMS: 1000, MaxAgeMS: 1200, DurationSeconds: 30, StopErrorBPS: 1000, MinStartsPerSecond: 5, IterationsPerSecond: 10, MaxVUs: 1}}
			payload, err := json.Marshal(i)
			if err != nil {
				t.Fatal(err)
			}
			op := contract.OperationIntent{RunID: "run", StepKey: "load", AttemptID: "a", OperationID: "op", Action: contract.ActionStart, Payload: payload}
			ref := executor.ProcessRef{Handle: "local", RunID: op.RunID, AttemptID: op.AttemptID, OperationID: op.OperationID}
			var result persistence.TrafficCompletion
			err = rt.finishLoadSummary(t.Context(), op, ref, &result, func() error { return s.ReleaseOutputs(ref) })
			if mode == "unknown" && ledger.writes != 2 {
				t.Fatal("missing confirmation")
			}
			if mode == "verified" || mode == "unknown" {
				if err != nil || s.releases != 1 || result.Output != s.Ref || result.Slot != "summary" {
					t.Fatalf("unexpected release: %v %+v", err, result)
				}
			} else if err == nil || s.releases != 0 || result.Output.Valid() {
				t.Fatalf("unverified workspace released: %v %+v", err, result)
			}
			if s.Ref.Valid() && errors.Is(s.lifecycle.Cleanup(t.Context(), s.Ref), artifact.ErrArtifactInUse) {
				t.Fatal("leaked artifact hold")
			}
		})
	}
}
