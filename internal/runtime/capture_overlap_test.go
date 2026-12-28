package runtime

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type captureTestStore struct {
	planned, earlyExit bool
	stopWrites         atomic.Int32
	stopRequest        string
	stopped, published atomic.Bool
	TrafficStore
	inspected, ready, finished atomic.Bool
	polls, proofWrites         atomic.Int32
	done                       chan struct{}
}

func (s *captureTestStore) RecordCall(context.Context, contract.ExecutionCall) error { return nil }
func (s *captureTestStore) ConfirmReceipt(context.Context, contract.ReceiptFact) error {
	return persistence.ErrReceiptMissing
}
func (s *captureTestStore) RecordReceipt(_ context.Context, f contract.ReceiptFact) error {
	if f.Call.NormalStop {
		if s.stopWrites.Add(1) == 1 {
			s.stopRequest = f.Call.RequestID
			return persistence.ErrExecutionWriteUnknown
		}
		if s.stopRequest == "" || s.stopRequest != f.Call.RequestID {
			return errors.New("stop receipt identity changed")
		}
	}
	if f.Snapshot != nil && f.Snapshot.OutputPresent {
		if s.proofWrites.Add(1) == 1 {
			return persistence.ErrExecutionWriteUnknown
		}
		s.inspected.Store(true)
	}
	return nil
}
func (s *captureTestStore) RecordStepReady(_ context.Context, f contract.ReceiptFact) error {
	if !s.inspected.Load() || !f.Snapshot.OutputPresent || s.ready.Swap(true) {
		return errors.New("missing or duplicate readiness")
	}
	return nil
}
func (s *captureTestStore) RecordStepWindow(_ context.Context, _, key string, w persistence.StepWindow) error {
	if key == "task" && (!s.ready.Load() || len(w.Prerequisites) != 1 || w.Prerequisites[0].Condition != "while_running") {
		return errors.New("early follower")
	}
	return nil
}
func (s *captureTestStore) StoreIntent(_ context.Context, i contract.OperationIntent, _ []artifact.ProtectedInput) error {
	if i.SlotGroup == nil || i.SlotGroup.CooperativeStop != s.planned || i.SlotGroup.Leader != "capture" || len(i.SlotGroup.Members) != 2 {
		return errors.New("missing group")
	}
	return nil
}
func (s *captureTestStore) ConfirmIntent(context.Context, contract.OperationIntent, []artifact.ProtectedInput) error {
	return nil
}
func (s *captureTestStore) MarkTrafficStepStarted(context.Context, contract.OperationIntent) error {
	return nil
}
func (s *captureTestStore) CompleteTrafficStep(_ context.Context, c persistence.TrafficCompletion) error {
	if c.StepKey == "task" {
		if c.Skipped || c.FailureCode != "" || c.Remote == nil {
			return errors.New("task not completed")
		}
		s.finished.Store(true)
		if !s.planned || s.earlyExit {
			close(s.done)
		}
	} else if s.earlyExit {
		if c.FailureCode != "normal_stop_not_confirmed" || c.Output.Valid() || s.stopped.Load() {
			return errors.New("natural exit satisfied planned stop")
		}
	} else if s.planned && (!s.published.Load() || c.StopReason != "stop_after" || c.FailureCode != "") {
		return errors.New("capture not finalized after trigger")
	}
	return nil
}
func (s *captureTestStore) Wait(ctx context.Context) error {
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *captureTestStore) ReleaseOutputs() error { return nil }

type overlapProvider struct {
	*executor.StartPool
	store *captureTestStore
}

func (p overlapProvider) Start(ctx context.Context, c contract.StartCall) (contract.StartReceipt, error) {
	reply, err := p.StartPool.Start(ctx, c, func(context.Context) (executor.PreparedLaunch, error) {
		return func(context.Context) (executor.LaunchResult, error) {
			result := executor.LaunchResult{Delivery: contract.Dispatched, Handle: c.Intent.StepKey}
			if c.Intent.StepKey == "capture" {
				result.LocalDone = p.store.done
			} else if c.Reservation == "" || !p.store.ready.Load() {
				return executor.LaunchResult{}, errors.New("unreserved start")
			}
			return result, nil
		}, nil
	})
	reply.Process = p.store
	return reply, err
}
func (*captureTestStore) Retire() {}

func (p overlapProvider) Control(_ context.Context, c contract.ControlCall) (contract.ControlReceipt, error) {
	state := &contract.OperationSnapshot{}
	if c.StepKey == "task" {
		state.Exited = true
		state.Reclaimed = true
		state.RemoteStatus = "succeeded"
	} else if c.NormalStop {
		if !p.store.planned || c.Action != contract.ActionStop || !p.store.finished.Load() || p.store.stopped.Swap(true) {
			return contract.ControlReceipt{}, errors.New("early or duplicate stop")
		}
		close(p.store.done)
	} else if p.store.stopped.Load() || ((!p.store.planned || p.store.earlyExit) && p.store.finished.Load()) {
		state.Exited = true
		state.Reclaimed = true
		code := 1
		if p.store.planned {
			code = 0
		}
		state.ExitCode = &code
	} else {
		state.OutputPresent = p.store.polls.Add(1) > 1
	}
	return contract.ControlReceipt{RequestID: c.RequestID, RunID: c.RunID, AttemptID: c.AttemptID, OperationID: c.OperationID, Action: c.Action, Snapshot: state, Delivery: contract.Dispatched, ObservedAt: time.Now()}, nil
}

// Real scheduler, Dispatcher, StartGate and cross-pool reservations. Tool
// processes and persistence are controlled substitutes.
func TestCaptureOverlapScheduler(t *testing.T) {
	t.Run("natural", func(t *testing.T) { testCaptureOverlap(t, false, false) })
	t.Run("stop_after", func(t *testing.T) { testCaptureOverlap(t, true, false) })
	t.Run("early_exit", func(t *testing.T) { testCaptureOverlap(t, true, true) })
}
func testCaptureOverlap(t *testing.T, planned, earlyExit bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	deadline, _ := ctx.Deadline()
	store := &captureTestStore{earlyExit: earlyExit, planned: planned, done: make(chan struct{})}
	defer func() {
		select {
		case <-store.done:
		default:
			close(store.done)
		}
	}()
	pools, err := executor.NewStartPools(map[string]int{"process": 1, "http": 1})
	if err != nil {
		t.Fatal(err)
	}
	bindings := map[dispatch.Binding]dispatch.ProviderBinding{}
	step := func(key, pool string, ref contract.Ref) planner.ExecutionStep {
		implementation := contract.Ref{ID: pool, Version: "v1"}
		p := overlapProvider{pools[pool], store}
		bindings[dispatch.Binding{Provider: implementation, Executor: implementation, Digest: "digest"}] = dispatch.ProviderBinding{Start: p, Control: p}
		return planner.ExecutionStep{ID: key, Capability: ref, BudgetMS: 4500, Binding: planner.ExecutionBinding{ProviderImplementation: implementation, ExecutorImplementation: implementation, ContractDigest: "digest"}}
	}
	capture := step("capture", "process", contract.Ref{ID: capability.HTTPRecordID, Version: "v1"})
	capture.Binding.Readiness = contract.CaptureOpenV1
	if planned {
		capture.StopAfter = &scenario.Dependency{Step: "task", Gate: scenario.AfterSuccess}
		capture.Intent = []byte(`{"endpoint":"http://localhost/sample","duration_seconds":3,"max_bytes":1000}`)
	}
	task := step("task", "http", contract.Ref{ID: "test.remote", Version: "v1"})
	task.AdapterContract = task.Capability
	capture.AdapterContract = originalSteps.adapters[capture.Capability]
	if planned {
		capture.Capability = contract.Ref{ID: "quality.trace", Version: "v1"}
	}
	policies := StepPolicies{
		adapters: map[contract.Ref]contract.Ref{task.Capability: task.AdapterContract, capture.Capability: capture.AdapterContract},
		implementations: map[contract.Ref]stepPolicy{
			capture.AdapterContract: adapterPolicies[capture.AdapterContract],
			task.AdapterContract:    {identify: func(op *contract.OperationIntent) error { op.ExternalKey = op.OperationID; return nil }, remote: (*TrafficRuntime).collectHarness},
		},
	}
	task.Dependencies = []scenario.Dependency{{Step: "capture", Gate: scenario.WhileRunning}}
	router, err := dispatch.New(bindings, func(context.Context, contract.OperationIntent, contract.ExecutionCall) error { return nil }, func(context.Context, contract.ControlCall) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	local, err := artifact.OpenLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	index := &handoffIndex{}
	pub, err := artifact.NewPublisher(local, index)
	if err != nil {
		t.Fatal(err)
	}
	lifecycle, err := artifact.NewLifecycle(pub, index)
	if err != nil {
		t.Fatal(err)
	}
	r := TrafficRuntime{Policies: policies, Collector: provider.RecordingCollector{Executor: store, Artifacts: store}, Parent: ctx, Store: store, Lifecycle: lifecycle, Dispatch: RecordedDispatch{Router: router, Ledger: store}}
	ctl := &trafficRunControl{gate: testStartGate(t, deadline, nil), stop: stop}
	err = r.scheduleSteps(ctx, persistence.AcceptedRun{RunID: "run", Deadline: deadline}, planner.Execution{Steps: []planner.ExecutionStep{task, capture}}, ctl)
	if err != nil || !store.finished.Load() || store.polls.Load() < 2 || store.proofWrites.Load() < 2 || store.published.Load() != (planned && !earlyExit) || planned && !earlyExit && store.stopWrites.Load() != 2 {
		t.Fatalf("capture overlap: %v", err)
	}
}

func (s *captureTestStore) OpenOutput(_ context.Context, _ executor.ProcessRef, name string) (io.ReadCloser, error) {
	if !s.stopped.Load() {
		return nil, errors.New("early output")
	}
	if name == "capture-status.json" {
		return io.NopCloser(strings.NewReader(`{"reason":"stop_after","count":1,"size_bytes":4}`)), nil
	}
	return io.NopCloser(strings.NewReader("flow")), nil
}
func (s *captureTestStore) Publish(_ context.Context, _ artifact.PublicationSpec, reader io.Reader, _ int64) (artifact.Record, error) {
	data, err := io.ReadAll(reader)
	if err != nil || string(data) != "flow" || s.published.Swap(true) {
		return artifact.Record{}, errors.New("invalid capture body")
	}
	return artifact.Record{Ref: contract.Ref{ID: "sample", Version: "v1"}}, nil
}
func TestStopAfterDecision(t *testing.T) {
	for _, gate := range []scenario.Gate{scenario.AfterSuccess, scenario.AfterTerminal} {
		o := &captureOverlap{stopAfter: &scenario.Dependency{Step: "task", Gate: gate}, trigger: make(chan bool, 1)}
		o.committed(persistence.TrafficCompletion{StepKey: "other"})
		if len(o.trigger) != 0 {
			t.Fatal("unrelated commit triggered stop")
		}
		o.committed(persistence.TrafficCompletion{StepKey: "task", FailureCode: "failed"})
		if len(o.trigger) != 1 || <-o.trigger != (gate == scenario.AfterTerminal) {
			t.Fatal(gate)
		}
	}
}
