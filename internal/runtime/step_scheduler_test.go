package runtime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type blockedStepStore struct {
	TrafficStore
	entered chan string
	release map[string]chan struct{}
	failure error
}

func (s blockedStepStore) CompleteTrafficStep(ctx context.Context, c persistence.TrafficCompletion) error {
	s.entered <- c.StepKey
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.release[c.StepKey]:
		if c.StepKey == "first" {
			return s.failure
		}
		return nil
	}
}

func TestStepSchedulerDrainsAfterCommitFailure(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	control := &trafficRunControl{gate: testStartGate(t, time.Now().Add(time.Minute), nil), stop: cancel}
	store := blockedStepStore{entered: make(chan string, 3), release: map[string]chan struct{}{"first": make(chan struct{}), "peer": make(chan struct{})}, failure: errors.New("step transaction failed")}
	r := TrafficRuntime{Parent: t.Context(), Store: store}
	plan := planner.Execution{Steps: []planner.ExecutionStep{{ID: "first"}, {ID: "peer"}, {ID: "third"}}}
	for i := range plan.Steps {
		plan.Steps[i].Capability = contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}
		plan.Steps[i].AdapterContract = contract.Ref{ID: capability.HTTPReplayAdapter, Version: "v1"}
	}
	done := make(chan error, 1)
	// Expired steps have no external attempt, but still need durable completion.
	go func() {
		done <- r.scheduleSteps(ctx, persistence.AcceptedRun{RunID: "run", Deadline: time.Now().Add(-time.Second)}, plan, control)
	}()
	for range 2 {
		select {
		case key := <-store.entered:
			if key == "third" {
				t.Fatal("unbounded worker")
			}
		case <-time.After(time.Second):
			t.Fatal("missing completion")
		}
	}
	close(store.release["first"])
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("ordinary starts not closed")
	}
	select {
	case <-done:
		t.Fatal("worker still writing when run returned")
	default:
	}
	close(store.release["peer"])
	select {
	case err := <-done:
		if !errors.Is(err, store.failure) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker not drained")
	}
	if len(store.entered) != 0 {
		t.Fatal("new worker started after failure")
	}
}

func TestSharedStepResources(t *testing.T) {
	recorder := planner.ExecutionStep{ID: "capture", Capability: contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}, AdapterContract: contract.Ref{ID: capability.HTTPRecordAdapter, Version: "v1"}}
	active := activeSteps{"capture": recorder}
	budget := newModelAllowance(planner.Execution{})
	recorder.ID = "another"
	recorder.Capability = contract.Ref{ID: "quality.trace", Version: "v1"}
	policies, err := NewStepPolicies(map[contract.Ref]contract.Ref{recorder.Capability: recorder.AdapterContract, active["capture"].Capability: recorder.AdapterContract})
	if err != nil {
		t.Fatal(err)
	}
	resources := map[string]string{}
	for _, s := range []planner.ExecutionStep{recorder, active["capture"]} {
		policy, err := policies.policyFor(s)
		if err != nil {
			t.Fatal(err)
		}
		resources[s.ID] = policy.exclusive
	}
	if !active.conflicts(recorder, budget, resources) {
		t.Fatal("recorder port reused concurrently")
	}
	if active.conflicts(planner.ExecutionStep{ID: "replay", Capability: contract.Ref{ID: capability.HTTPReplayID}}, budget, resources) {
		t.Fatal("independent replay blocked")
	}
	first := planner.ExecutionStep{ID: "one", Limits: map[string]int64{"model_calls": 1}}
	second := planner.ExecutionStep{ID: "two", Limits: first.Limits}
	budget = newModelAllowance(planner.Execution{Steps: []planner.ExecutionStep{first, second}, ModelBudget: &planner.ModelBudget{Limit: 1}})
	active = activeSteps{"one": first}
	if !active.conflicts(second, budget, resources) {
		t.Fatal("second task consumed unsettled model allowance")
	}
}

type stopReceipts struct {
	ExecutionLedger
	saved chan string
}

func (l stopReceipts) RecordReceipt(_ context.Context, fact contract.ReceiptFact) error {
	l.saved <- fact.Call.RequestID
	return nil
}

func TestConcurrentOutageStopReceipts(t *testing.T) {
	ledger := stopReceipts{saved: make(chan string, 2)}
	r := TrafficRuntime{Parent: t.Context(), Dispatch: RecordedDispatch{Ledger: ledger}}
	control := &trafficRunControl{outage: &trafficStorageOutage{}, unconfirmed: true}
	var workers sync.WaitGroup
	for _, id := range []string{"a", "b"} {
		workers.Go(func() {
			stop := &unrecordedStop{fact: contract.ReceiptFact{Call: contract.ExecutionCall{RequestID: id}}}
			if err := r.reconcileStorage(control, stop); err != nil {
				t.Error(err)
			}
		})
	}
	workers.Wait()
	if len(ledger.saved) != 2 || <-ledger.saved == <-ledger.saved {
		t.Fatal("missing or duplicated stop receipt")
	}
}

func TestStepSchedulerConfiguredLimit(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	control := &trafficRunControl{gate: testStartGate(t, time.Now().Add(time.Minute), nil), stop: cancel}
	release := make(chan struct{})
	store := blockedStepStore{entered: make(chan string, 3), release: map[string]chan struct{}{"a": release, "b": release, "c": release}}
	limit := uint16(3)
	r := TrafficRuntime{Parent: ctx, Store: store, MaxActiveSteps: &limit}
	var plan planner.Execution
	for _, id := range []string{"a", "b", "c"} {
		plan.Steps = append(plan.Steps, planner.ExecutionStep{ID: id, Capability: contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}, AdapterContract: contract.Ref{ID: capability.HTTPReplayAdapter, Version: "v1"}})
	}
	done := make(chan error, 1)
	go func() {
		done <- r.scheduleSteps(ctx, persistence.AcceptedRun{RunID: "run", Deadline: time.Now().Add(-time.Second)}, plan, control)
	}()
	for range 3 {
		select {
		case <-store.entered:
		case <-time.After(time.Second):
			close(release)
			t.Fatal("third worker blocked")
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
