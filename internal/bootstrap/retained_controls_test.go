package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type priorProcess struct{ controls, released, cleaned int }

func (*priorProcess) Start(context.Context, contract.StartCall) (contract.StartReceipt, error) {
	panic("historical start")
}
func (p *priorProcess) Control(_ context.Context, c contract.ControlCall) (contract.ControlReceipt, error) {
	p.controls++
	return contract.ControlReceipt{RequestID: c.RequestID, RunID: c.RunID, AttemptID: c.AttemptID, OperationID: c.OperationID, Action: c.Action, Delivery: contract.Dispatched}, nil
}
func (p *priorProcess) ReleaseRecovered(contract.RecoveryAttempt) error { p.released++; return nil }
func (p *priorProcess) CleanRecovered(contract.RecoveryAttempt) error   { p.cleaned++; return nil }

func TestRetainedProcessControls(t *testing.T) {
	dir, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := dir.Provider(contract.Ref{ID: "k6", Version: "v1"})
	if !ok {
		t.Fatal("missing k6")
	}
	tool, script := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, mode := range []string{"process", "docker", "k8s"} {
		t.Run(mode, func(t *testing.T) {
			env := ""
			if mode != "process" {
				env = strings.Repeat("c", 64)
			}
			canon, err := processBinding(p, tool, script+env)
			if err != nil {
				t.Fatal(err)
			}
			old := canon
			old.Digest, err = digestWithOrder(canon.Provider, canon.Executor, p.Metadata, []contract.Action{contract.ActionInspect, contract.ActionStart, contract.ActionCollect, contract.ActionStop}, tool, script+env)
			if err != nil || old == canon {
				t.Fatalf("invalid prior key %v", err)
			}
			b := planner.ExecutionBinding{Provider: p.Metadata, ProviderImplementation: old.Provider, ExecutorImplementation: old.Executor, ContractDigest: old.Digest, ToolArtifactSHA256: tool, SupportArtifactSHA256: script, EnvironmentSHA256: env, ExecutionMode: mode}
			raw, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			a := contract.RecoveryAttempt{OperationType: "start", RunID: "run", StepKey: "step", AttemptID: "one", OperationID: "op", StartRecorded: true, Reclaimed: true, Handle: "original", Provider: old.Provider, Executor: old.Executor, BindingDigest: old.Digest, Binding: raw}
			runner := new(priorProcess)
			ordinary := dispatch.ProviderBinding{Start: runner, Control: runner, OutageStop: runner}
			register := func(attempt contract.RecoveryAttempt, current dispatch.Binding) map[dispatch.Binding]dispatch.ProviderBinding {
				live := map[dispatch.Binding]dispatch.ProviderBinding{current: ordinary}
				PendingControls([]contract.RecoveryRun{{RunID: "run", Attempts: []contract.RecoveryAttempt{attempt, attempt}}}).RetainProcesses(dir, live)
				return live
			}
			live := register(a, canon)
			if len(live) != 2 || live[old] != (dispatch.ProviderBinding{Control: runner}) || live[canon] != ordinary {
				t.Fatalf("unexpected registrations %v", live)
			}
			d, err := dispatch.New(live, func(context.Context, contract.OperationIntent, contract.ExecutionCall) error { return nil }, func(_ context.Context, c contract.ControlCall) error {
				if c.Handle != a.Handle {
					return errors.New("foreign handle")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			c := contract.ControlCall{RequestID: "inspect", RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID, OperationID: a.OperationID, Action: contract.ActionInspect, Handle: a.Handle, Deadline: time.Now().Add(time.Minute), Provider: old.Provider, Executor: old.Executor, BindingDigest: old.Digest}
			if _, err = d.Control(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			c.Action, c.RequestID = contract.ActionStop, "stop"
			if _, err = d.Control(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			c.Handle = "foreign"
			if _, err = d.Control(context.Background(), c); err == nil {
				t.Fatal("accepted wrong handle")
			}
			if err = d.ReleaseRecovered(a); err != nil {
				t.Fatal(err)
			}
			if err = d.CleanRecovered(a); err != nil {
				t.Fatal(err)
			}
			if runner.controls != 2 || runner.released != 1 || runner.cleaned != 1 {
				t.Fatalf("unexpected calls %+v", runner)
			}
			for name, change := range map[string]func(*contract.RecoveryAttempt){
				"missing start":   func(x *contract.RecoveryAttempt) { x.StartRecorded = false },
				"not dispatched":  func(x *contract.RecoveryAttempt) { x.NotDispatched = true },
				"conflict":        func(x *contract.RecoveryAttempt) { x.IdentityConflict = true },
				"foreign run":     func(x *contract.RecoveryAttempt) { x.RunID = "other" },
				"wrong type":      func(x *contract.RecoveryAttempt) { x.OperationType = "stop" },
				"wrong executor":  func(x *contract.RecoveryAttempt) { x.Executor.Version = "v2" },
				"wrong digest":    func(x *contract.RecoveryAttempt) { x.BindingDigest = canon.Digest },
				"invalid binding": func(x *contract.RecoveryAttempt) { x.Binding = nil },
			} {
				x := a
				change(&x)
				if len(register(x, canon)) != 1 {
					t.Error(name)
				}
			}
			for _, change := range [][2]string{{script, script + env}, {tool, tool + env}, {tool, script + env + "changed"}} {
				drift, err := processBinding(p, change[0], change[1])
				if err != nil {
					t.Fatal(err)
				}
				if len(register(a, drift)) != 1 {
					t.Error("reused changed executable, script or workload")
				}
			}
			changed := p
			changed.Spec.Operations = []contract.Action{contract.ActionStart, contract.ActionInspect, contract.ActionStop}
			if originalOrder(old, changed, tool, script+env) {
				t.Error("accepted different operation set")
			}
		})
	}
}
