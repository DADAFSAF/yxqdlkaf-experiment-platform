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
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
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
	gap       artifact.Availability
}

func (s *loadPublication) ChangeAvailability(_ context.Context, ref contract.Ref, from, to artifact.Availability) error {
	if ref != s.Ref || from != artifact.Available || s.gap != "" || to != artifact.Missing {
		return artifact.ErrLifecycleChanged
	}
	s.gap = to
	return nil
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
	if s.gap != "" {
		r.Available = false
		return artifact.LifecycleRecord{Record: r, State: s.gap}, nil
	}
	return artifact.LifecycleRecord{Record: r, State: artifact.Available}, nil
}
func (s *loadPublication) OpenOutput(context.Context, executor.ProcessRef, string) (io.ReadCloser, error) {
	raw := `{"operation_id":"op","iterations":6,"starts":4,"include_timeouts":false}`
	if s.mode == "ambiguous" {
		raw = `{"operation_id":"other",` + raw[1:]
	}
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
func loadSummaryIntent(t *testing.T) []byte {
	t.Helper()
	i := capability.HTTPLoadIntent{Source: contract.Ref{ID: "source", Version: "1"}, ToolVersion: "v1", Method: "GET", Endpoint: "https://fixture.invalid/path", Metric: "endpoint_request_starts", Curve: "constant-arrival-rate", Controls: capability.LoadControls{WindowMS: 500, StableMS: 1000, MaxAgeMS: 1200, DurationSeconds: 30, StopErrorBPS: 1000, MinStartsPerSecond: 5, IterationsPerSecond: 10, MaxVUs: 1}}
	payload, err := json.Marshal(i)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestLoadSummaryPreservation(t *testing.T) {
	for _, mode := range []string{"verified", "unknown", "unresolved", "partial", "ambiguous", "attempt", "slot", "version", "digest", "missing body"} {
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
			payload := loadSummaryIntent(t)
			op := contract.OperationIntent{RunID: "run", StepKey: "load", AttemptID: "a", OperationID: "op", Action: contract.ActionStart, Payload: payload}
			ref := executor.ProcessRef{Handle: "local", RunID: op.RunID, AttemptID: op.AttemptID, OperationID: op.OperationID}
			var result persistence.TrafficCompletion
			err = rt.finishLoadSummary(t.Context(), op, ref, &result, func() error { return s.ReleaseOutputs(ref) })
			if mode == "ambiguous" && (s.Ref.Valid() || ledger.writes != 0) {
				t.Fatal("ambiguous summary was published or verified")
			}
			if (mode == "missing body") != (s.gap == artifact.Missing) {
				t.Fatalf("unexpected persisted gap for %s: %s", mode, s.gap)
			}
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

type loadRestartLedger struct {
	trafficRecoveryFixture
	expectedPayload string
	record          artifact.Record
	lookupErr       error
	writes          int
	afterRecord     func()
}

func (s *loadRestartLedger) UnfinishedTrafficSteps(context.Context, string) (map[string]bool, error) {
	return map[string]bool{"load": true}, nil
}

func (s *loadRestartLedger) OriginalLoadSummary(context.Context, contract.RecoveryAttempt) (artifact.Record, bool, error) {
	return s.record, true, s.lookupErr
}

func (s *loadRestartLedger) RecordLoadPublication(_ context.Context, op contract.OperationIntent, rec artifact.Record) error {
	if s.expectedPayload != "" && string(op.Payload) != s.expectedPayload {
		return artifact.ErrIntegrity
	}
	if op.OperationID != "op" || op.AttemptID != "a" || rec.Identity.AttemptID != op.AttemptID || rec.Identity.OutputSlot != "summary" {
		return artifact.ErrIntegrity
	}
	s.writes++
	if s.afterRecord != nil {
		s.afterRecord()
	}
	return nil
}

func TestDatasetLoadRestart(t *testing.T) {
	store, err := artifact.OpenLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	index := &loadPublication{}
	publisher, err := artifact.NewPublisher(store, index)
	if err != nil {
		t.Fatal(err)
	}
	life, err := artifact.NewLifecycle(publisher, index)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := publisher.Publish(t.Context(), artifact.PublicationSpec{
		Identity: artifact.PublicationIdentity{AttemptID: "a", OutputSlot: "summary"},
		Kind:     contract.Ref{ID: "load-summary", Version: "v1"}, OriginalName: "summary.json",
	}, strings.NewReader(`{"operation_id":"op","iterations":6,"starts":4,"include_timeouts":false}`), 4096)
	if err != nil {
		t.Fatal(err)
	}

	var intent capability.HTTPLoadIntent
	if err := json.Unmarshal(loadSummaryIntent(t), &intent); err != nil {
		t.Fatal(err)
	}
	intent.DatasetStep = "generate"
	intent.Sample = contract.Ref{ID: "sample", Version: "2"}
	payload, err := json.Marshal(intent)
	if err != nil {
		t.Fatal(err)
	}
	generate := planner.ExecutionStep{ID: "generate", Capability: capability.GeneratorRef, AdapterContract: originalSteps.adapters[capability.GeneratorRef], Binding: recoveryTestBinding()}
	generate.Binding.ProviderImplementation = contract.Ref{ID: capability.GeneratorImplementation, Version: "v1"}
	load := planner.ExecutionStep{ID: "load", Capability: capability.HTTPLoadRef, AdapterContract: originalSteps.adapters[capability.HTTPLoadRef], Binding: recoveryTestBinding(), Intent: payload,
		Inputs: map[string]scenario.Source{"sample": {Artifact: &intent.Sample}, "dataset": {Step: generate.ID, Output: "dataset"}}}
	load.Binding.ProviderImplementation = contract.Ref{ID: capability.K6Implementation, Version: "v1"}
	attempt := func(step planner.ExecutionStep, id, op string) contract.RecoveryAttempt {
		return contract.RecoveryAttempt{RunID: "run", StepKey: step.ID, AttemptID: id, OperationID: op, OperationType: "start",
			StartRecorded: true, Handle: "local-" + id, Reclaimed: true, BindingDigest: step.Binding.ContractDigest,
			Provider: step.Binding.ProviderImplementation, Executor: step.Binding.ExecutorImplementation}
	}
	run := contract.RecoveryRun{RunID: "run", PlanID: "plan", Status: "running", TerminalIncomplete: true,
		Attempts: []contract.RecoveryAttempt{attempt(generate, "previous", "done"), attempt(load, "a", "op")}}
	ledger := &loadRestartLedger{record: rec, expectedPayload: string(payload)}
	recovery := TrafficRecovery{Plans: frozenPolicyPlan{generate, load}, Store: ledger, Lifecycle: life,
		ReleaseOriginal: func(a contract.RecoveryAttempt) error {
			if a.OperationID != "op" || ledger.writes != 1 {
				t.Fatalf("unexpected release: %s", a.OperationID)
			}
			return nil
		}}
	if err := recovery.Sweep(t.Context(), []contract.RecoveryRun{run}); err != nil {
		t.Fatal(err)
	}
	if !ledger.finished || ledger.writes != 1 || len(ledger.steps) != 1 || ledger.steps[0].Output != rec.Ref ||
		ledger.steps[0].StepKey != "load" || ledger.steps[0].FailureCode != "recovery_result_unconfirmed" {
		t.Fatalf("recovered more than the pending load summary: %+v", ledger.steps)
	}
}

func TestLoadSummaryRestart(t *testing.T) {
	binding := recoveryTestBinding()
	binding.ProviderImplementation = contract.Ref{ID: capability.K6Implementation, Version: "v1"}
	step := planner.ExecutionStep{
		ID: "load", Capability: capability.HTTPLoadRef, AdapterContract: originalSteps.adapters[capability.HTTPLoadRef],
		Binding: binding, Intent: loadSummaryIntent(t),
	}
	attempt := contract.RecoveryAttempt{
		RunID: "run", StepKey: step.ID, AttemptID: "a", OperationID: "op", OperationType: "start",
		StartRecorded: true, Handle: "local", Reclaimed: true, BindingDigest: binding.ContractDigest,
		Provider: binding.ProviderImplementation, Executor: binding.ExecutorImplementation,
	}
	runs := []contract.RecoveryRun{{RunID: "run", PlanID: "plan", Status: "running", TerminalIncomplete: true, Attempts: []contract.RecoveryAttempt{attempt}}}
	for _, mode := range []string{"recollect", "published", "manual_review", "ambiguous", "ambiguous_published", "lookup_timeout", "cancel_after_verify"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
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
			life, err := artifact.NewLifecycle(publisher, s)
			if err != nil {
				t.Fatal(err)
			}
			ledger := &loadRestartLedger{lookupErr: artifact.ErrNotIndexed}
			switch mode {
			case "published", "manual_review", "ambiguous_published":
				raw := `{"operation_id":"op","iterations":6,"starts":4,"include_timeouts":false}`
				if mode == "ambiguous_published" {
					raw = `{"operation_id":"other",` + raw[1:]
				}
				ledger.record, ledger.lookupErr = publisher.Publish(ctx, artifact.PublicationSpec{
					Identity: artifact.PublicationIdentity{AttemptID: "a", OutputSlot: "summary"}, Kind: contract.Ref{ID: "load-summary", Version: "v1"}, OriginalName: "summary.json",
				}, strings.NewReader(raw), 4096)
				if ledger.lookupErr != nil {
					t.Fatal(ledger.lookupErr)
				}
				s.mode = "partial" // The published version must stand on its own.
			case "recollect":
				ledger.afterRecord = func() {
					ref := s.Ref
					done := make(chan error, 1)
					go func() { done <- life.Cleanup(ctx, ref) }()
					if err := <-done; !errors.Is(err, artifact.ErrArtifactInUse) {
						t.Fatalf("cleanup during proof write: %v", err)
					}
				}
			case "lookup_timeout":
				ledger.lookupErr = context.DeadlineExceeded
			case "cancel_after_verify":
				ledger.afterRecord = cancel
			}
			releases := 0
			recovery := TrafficRecovery{
				Plans: frozenPolicyPlan{step}, Store: ledger, Lifecycle: life,
				LoadCollector: provider.K6Collector{Executor: s, Artifacts: publisher},
				ReleaseOriginal: func(a contract.RecoveryAttempt) error {
					if a.OperationID != attempt.OperationID || a.Handle != attempt.Handle || ledger.writes != 1 {
						t.Fatal("release before original proof")
					}
					releases++
					return nil
				},
				CleanOriginal: func(contract.RecoveryAttempt) error { t.Error("deleted load workspace during recovery"); return nil },
			}
			if mode == "manual_review" {
				run := runs[0]
				run.Status = "needs_review"
				if err := recovery.recoverIsolated(ctx, run, "other"); err != nil || releases != 0 || ledger.writes != 0 || len(ledger.steps) != 0 || ledger.finished {
					t.Fatalf("unrelated review affected load: %v", err)
				}
				err = recovery.recoverIsolated(ctx, run, attempt.OperationID)
			} else {
				err = recovery.Sweep(ctx, runs)
			}
			if mode == "cancel_after_verify" {
				if !errors.Is(err, context.Canceled) || ledger.writes != 1 || !s.Ref.Valid() || ledger.finished || releases != 0 || len(ledger.steps) != 0 {
					t.Fatalf("lost cancellation after verification: %v releases=%d steps=%v", err, releases, ledger.steps)
				}
				// A fresh sweep can only verify the existing artifact. The original
				// output is no longer usable and must never replace the indexed version.
				s.mode = "partial"
				ledger = &loadRestartLedger{record: s.Record}
				recovery.Store = ledger
				err = recovery.Sweep(t.Context(), runs)
			}
			switch mode {
			case "recollect", "published", "cancel_after_verify", "manual_review":
				if err != nil || !ledger.finished || releases != 1 || len(ledger.steps) != 1 {
					t.Fatalf("restart: %v releases=%d steps=%v", err, releases, ledger.steps)
				}
				got := ledger.steps[0]
				if !s.Ref.Valid() || got.Output != s.Ref || got.Slot != "summary" || got.FailureCode != "recovery_result_unconfirmed" {
					t.Fatalf("wrong recovered conclusion: %+v", got)
				}
			default:
				if err == nil || ledger.finished || releases != 0 || len(ledger.steps) != 0 {
					t.Fatalf("premature completion: %v releases=%d steps=%v", err, releases, ledger.steps)
				}
				if ledger.writes != 0 || mode != "ambiguous_published" && s.Ref.Valid() {
					t.Fatal("invalid evidence published or verified")
				}
				if mode == "lookup_timeout" && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("lost lookup timeout: %v", err)
				}
			}
			if s.Ref.Valid() && errors.Is(life.Cleanup(t.Context(), s.Ref), artifact.ErrArtifactInUse) {
				t.Fatal("leaked read hold")
			}
		})
	}
}
