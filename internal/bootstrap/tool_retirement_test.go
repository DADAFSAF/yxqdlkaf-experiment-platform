package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

type retirementPermit struct{ deadline time.Time }

func (p retirementPermit) Deadline() time.Time                                     { return p.deadline }
func (retirementPermit) Done() <-chan struct{}                                     { return nil }
func (retirementPermit) Check(ctx context.Context, _ contract.StartIdentity) error { return ctx.Err() }
func (retirementPermit) Claim(ctx context.Context, _ contract.StartIdentity) error { return ctx.Err() }

type retirementProbe struct{ starts, controls atomic.Int32 }

func (p *retirementProbe) Start(context.Context, contract.StartCall) (contract.StartReceipt, error) {
	p.starts.Add(1)
	return contract.StartReceipt{}, errors.New("unexpected start")
}
func (p *retirementProbe) Control(_ context.Context, c contract.ControlCall) (contract.ControlReceipt, error) {
	p.controls.Add(1)
	return contract.ControlReceipt{RequestID: c.RequestID, RunID: c.RunID, AttemptID: c.AttemptID, OperationID: c.OperationID, Action: c.Action, Delivery: contract.Dispatched}, nil
}

func TestRetiredToolConcurrentStartAndStop(t *testing.T) {
	dir := recordingCatalog(t, "", "", "control only")
	decl, _ := dir.Provider(contract.Ref{ID: "mitmdump", Version: "v1"})
	key, err := processBinding(decl, "tool", "addon")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(planner.ExecutionBinding{Provider: decl.Metadata, ProviderImplementation: key.Provider, ExecutorImplementation: key.Executor, ContractDigest: key.Digest})
	if err != nil {
		t.Fatal(err)
	}
	old, next := new(retirementProbe), new(retirementProbe)
	replacement := key
	replacement.Executor.Version = "v2"
	bindings := map[dispatch.Binding]dispatch.ProviderBinding{
		key: {Start: old, Control: old}, replacement: {Start: next, Control: next},
	}
	guard := StartGuard(dir, func(context.Context, contract.OperationIntent, contract.ExecutionCall) error { return nil })
	validate := func(context.Context, contract.ControlCall) error { return nil }
	router, err := dispatch.New(bindings, guard, validate)
	if err != nil {
		t.Fatal(err)
	}
	end := time.Now().Add(time.Minute)
	start := contract.StartCall{RequestID: "new", Permit: retirementPermit{end}, Intent: contract.OperationIntent{Action: contract.ActionStart, RunID: "new-run", StepKey: "step", AttemptID: "new-attempt", OperationID: "new-operation", Binding: raw, Provider: key.Provider, Executor: key.Executor, BindingDigest: key.Digest, Deadline: end}}
	stop := contract.ControlCall{Action: contract.ActionStop, RequestID: "stop", RunID: "old-run", StepKey: "step", AttemptID: "old-attempt", OperationID: "original", Handle: "original-handle", Binding: raw, Provider: key.Provider, Executor: key.Executor, BindingDigest: key.Digest, Deadline: end}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { <-ready; _, e := router.Start(t.Context(), start); done <- e }()
	close(ready)
	reply, err := router.Control(t.Context(), stop)
	startErr := <-done
	if !errors.Is(startErr, runtime.ErrUnsupportedPlan) || err != nil || reply.Delivery != contract.Dispatched {
		t.Fatalf("start %v stop %v %+v", startErr, err, reply)
	}
	delete(bindings, key)
	missing, err := dispatch.New(bindings, guard, validate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = missing.Control(t.Context(), stop); err == nil {
		t.Fatal("used replacement executor")
	}
	if old.controls.Load() != 1 || old.starts.Load() != 0 || next.starts.Load() != 0 || next.controls.Load() != 0 {
		t.Fatal("unexpected dispatch")
	}
}
