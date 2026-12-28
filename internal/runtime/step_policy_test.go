package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type frozenPolicyPlan []planner.ExecutionStep

func (p frozenPolicyPlan) Find(context.Context, string) (planner.Snapshot, error) {
	return planner.Snapshot{PlanRef: planner.PlanRef{ID: "plan", Digest: "digest", Generation: "g"}, Execution: planner.Execution{Steps: p}}, nil
}

func TestFrozenPolicyAdmissionAndRecovery(t *testing.T) {
	record := planner.ExecutionStep{ID: "record", Capability: contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}, AdapterContract: contract.Ref{ID: capability.HTTPRecordAdapter, Version: "v1"}}
	pre := planner.ExecutionStep{ID: "pre", Capability: contract.Ref{ID: "infra.middleware.preflight", Version: "v1"}}
	pre.Binding.ProviderImplementation = contract.Ref{ID: contract.MiddlewareProvider, Version: "v1"}
	deploy := pre
	deploy.ID = "deploy"
	deploy.Capability.ID = "infra.middleware.deploy"
	wrong := record
	wrong.Binding = pre.Binding
	bad := record
	bad.ID = "unknown"
	bad.Capability.Version = "v2"
	for name, steps := range map[string]frozenPolicyPlan{
		"empty": {}, "retired pair": {pre, deploy}, "ordinary then retired": {record, pre, deploy}, "retired task": {{ID: "task", Capability: capability.HarnessTaskRef}}, "unknown sibling": {record, bad}, "wrong provider": {wrong}, "reversed": {deploy, pre}, "incomplete": {pre}, "mixed": {pre, record},
	} {
		t.Run(name, func(t *testing.T) {
			store := &uncertainStore{}
			r := TrafficRuntime{DeploymentPaused: func() (bool, error) { return false, nil }, Parent: t.Context(), Store: store, Plans: steps, Generation: "g", Gate: &AdmissionGate{recovered: true}, CheckPlan: func(context.Context, planner.Snapshot) error { t.Fatal("invalid plan reached preflight"); return nil }}
			_, err := r.Submit(t.Context(), "g:key", persistence.Submission{PlanID: "plan", PlanDigest: "digest"})
			if !errors.Is(err, ErrUnsupportedPlan) || store.attempts != 0 || r.Gate.slot.Load() != nil {
				t.Fatalf("admission escaped: %v", err)
			}
			recoveryStore := &trafficRecoveryFixture{}
			recovery := TrafficRecovery{Store: recoveryStore, Plans: steps}
			err = recovery.Sweep(t.Context(), []contract.RecoveryRun{{RunID: "run", PlanID: "plan", Status: "running", TerminalIncomplete: true}})
			if !errors.Is(err, ErrUnsupportedPlan) || recoveryStore.finished || len(recoveryStore.steps) != 0 {
				t.Fatalf("unsafe recovery: %v", err)
			}
		})
	}
	sentinel := errors.New("preflight reached")
	valid := []frozenPolicyPlan{{record}}
	for _, ref := range []contract.Ref{capability.GeneratorRef, capability.ComparisonRef, capability.NetworkLatencyRef, capability.HTTPLoadRef, {ID: capability.HTTPReplayID, Version: "v1"}} {
		valid = append(valid, frozenPolicyPlan{{ID: "step", Capability: ref, AdapterContract: originalSteps.adapters[ref]}})
	}
	for _, steps := range valid {
		r := TrafficRuntime{DeploymentPaused: func() (bool, error) { return false, nil }, Parent: t.Context(), Gate: &AdmissionGate{recovered: true}, Store: &uncertainStore{}, Plans: steps, Generation: "g", CheckPlan: func(context.Context, planner.Snapshot) error { return sentinel }}
		if _, err := r.Submit(t.Context(), "g:key", persistence.Submission{PlanID: "plan", PlanDigest: "digest"}); !errors.Is(err, sentinel) {
			t.Fatalf("policy for %v failed: %v", steps[0].Capability, err)
		}
	}
}

func TestRecoveryValidatesEveryBindingBeforeReleasingFirstStep(t *testing.T) {
	for name, change := range map[string]func(*contract.RecoveryAttempt){
		"provider":        func(a *contract.RecoveryAttempt) { a.Provider.Version = "v2" },
		"executor":        func(a *contract.RecoveryAttempt) { a.Executor.ID = "other" },
		"digest":          func(a *contract.RecoveryAttempt) { a.BindingDigest = "replacement" },
		"foreign run":     func(a *contract.RecoveryAttempt) { a.RunID = "other" },
		"unknown step":    func(a *contract.RecoveryAttempt) { a.StepKey = "other" },
		"same attempt":    func(a *contract.RecoveryAttempt) { a.AttemptID = "attempt-record" },
		"same operation":  func(a *contract.RecoveryAttempt) { a.OperationID = "operation-record" },
		"missing attempt": func(a *contract.RecoveryAttempt) { a.AttemptID = "" },
		"duplicate":       func(a *contract.RecoveryAttempt) { a.StepKey = "record" },
	} {
		t.Run(name, func(t *testing.T) {
			store := &pairedReviewFixture{}
			recovery := TrafficRecovery{Plans: store, Store: store, ReleaseOriginal: func(contract.RecoveryAttempt) error {
				t.Fatal("released before validating all steps")
				return nil
			}}
			run := contract.RecoveryRun{RunID: "run", PlanID: "plan", Status: "running", TerminalIncomplete: true}
			for _, key := range []string{"record", "play"} {
				b := recoveryTestBinding()
				run.Attempts = append(run.Attempts, contract.RecoveryAttempt{
					OperationType: "start", RunID: "run", StepKey: key, AttemptID: "attempt-" + key, OperationID: "operation-" + key,
					Provider: b.ProviderImplementation, Executor: b.ExecutorImplementation, BindingDigest: b.ContractDigest,
					Handle: "handle-" + key, StartRecorded: true, Reclaimed: true,
				})
			}
			change(&run.Attempts[1])
			err := recovery.Sweep(t.Context(), []contract.RecoveryRun{run})
			if !errors.Is(err, persistence.ErrReceiptConflict) || store.finished || len(store.steps) != 0 {
				t.Fatalf("unexpected recovery: %v %+v", err, store)
			}
		})
	}
}

func TestExtensionRecoveryUsesFrozenAdapter(t *testing.T) {
	ref := contract.Ref{ID: "quality.trace", Version: "v1"}
	key := contract.Ref{ID: capability.HTTPRecordAdapter, Version: "v1"}
	refs := map[contract.Ref]contract.Ref{ref: key}
	policies, err := NewStepPolicies(refs)
	if err != nil {
		t.Fatal(err)
	}
	delete(refs, ref)
	for _, adapter := range []contract.Ref{key, {}, {ID: capability.HTTPReplayAdapter, Version: "v1"}} {
		store := &trafficRecoveryFixture{}
		plan := frozenPolicyPlan{{ID: "record", Capability: ref, AdapterContract: adapter, Binding: recoveryTestBinding()}}
		recovery := TrafficRecovery{Policies: policies, Store: store, Plans: plan}
		err := recovery.Sweep(t.Context(), []contract.RecoveryRun{{RunID: "run", PlanID: "plan", Status: "accepted", TerminalIncomplete: true}})
		if adapter == key {
			if err != nil || !store.finished || len(store.steps) != 1 || store.steps[0].FailureCode != "recovery_not_dispatched" {
				t.Fatal("recovery failed", err)
			}
		} else if !errors.Is(err, ErrUnsupportedPlan) || store.finished || len(store.steps) != 0 {
			t.Fatal("invalid adapter reached recovery", err)
		}
	}
}

func TestSustainedPolicyRejectsInvalidSourceBeforeBinding(t *testing.T) {
	load := planner.ExecutionStep{ID: "source", Capability: capability.HTTPLoadRef, AdapterContract: originalSteps.adapters[capability.HTTPLoadRef]}
	fault := planner.ExecutionStep{ID: "child", Capability: capability.NetworkLatencyRef, AdapterContract: originalSteps.adapters[capability.NetworkLatencyRef], Dependencies: []scenario.Dependency{{Step: "source", Gate: scenario.WhileRunning}}}
	r := TrafficRuntime{}
	for _, steps := range [][]planner.ExecutionStep{{load, fault}, {fault, load}} {
		c := &trafficRunControl{}
		if _, err := r.bindSustained(t.Context(), planner.Execution{Steps: steps}, c); err != nil || c.latencyStep != "child" {
			t.Fatalf("valid measured pair: %v", err)
		}
	}
	capture := load
	capture.Capability = contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}
	capture.AdapterContract = originalSteps.adapters[capture.Capability]
	capture.Binding.Readiness = contract.CaptureOpenV1
	duplicate := fault
	duplicate.Dependencies = append([]scenario.Dependency{}, fault.Dependencies[0], fault.Dependencies[0])
	wrong := load
	wrong.ID = "other"
	for name, steps := range map[string][]planner.ExecutionStep{"readiness instead of measurement": {capture, fault}, "duplicate": {load, duplicate}, "unknown parent": {wrong, fault}, "extra step": {load, fault, wrong}, "missing parent": {fault}} {
		c := &trafficRunControl{}
		if _, err := r.Policies.executionPolicies(steps); !errors.Is(err, ErrUnsupportedPlan) {
			t.Fatalf("%s passed preflight: %v", name, err)
		}
		if _, err := r.bindSustained(t.Context(), planner.Execution{Steps: steps}, c); !errors.Is(err, ErrUnsupportedPlan) || c.latencyStep != "" || c.overlap != nil {
			t.Fatalf("%s opened a binding: %v", name, err)
		}
	}
}

func TestSustainedLoadWithPreparation(t *testing.T) {
	step := func(id string, ref contract.Ref) planner.ExecutionStep {
		return planner.ExecutionStep{ID: id, Capability: ref, AdapterContract: originalSteps.adapters[ref]}
	}
	prep := step("first", capability.HTTPTaskRef)
	load := step("pressure", capability.HTTPLoadRef)
	load.Dependencies = []scenario.Dependency{{Step: prep.ID, Gate: scenario.AfterSuccess}}
	fault := step("delay", capability.NetworkLatencyRef)
	fault.Dependencies = []scenario.Dependency{{Step: load.ID, Gate: scenario.WhileRunning}}
	r := TrafficRuntime{}
	for _, steps := range [][]planner.ExecutionStep{{prep, load, fault}, {fault, prep, load}, {load, fault, prep}} {
		c := &trafficRunControl{}
		if _, err := r.bindSustained(t.Context(), planner.Execution{Steps: steps}, c); err != nil || c.latencyStep != fault.ID {
			t.Fatalf("could not bind measured pair: %v", err)
		}
	}
	for _, gate := range []scenario.Gate{"", scenario.AfterTerminal, scenario.WhenReady, scenario.WhileRunning} {
		bad := load
		bad.Dependencies = nil
		if gate != "" {
			bad.Dependencies = []scenario.Dependency{{Step: prep.ID, Gate: gate}}
		}
		if _, err := r.Policies.executionPolicies([]planner.ExecutionStep{fault, bad, prep}); !errors.Is(err, ErrUnsupportedPlan) {
			t.Fatalf("unsafe preparation gate %q admitted: %v", gate, err)
		}
	}
	second := step("other", capability.HTTPTaskRef)
	second.Dependencies = []scenario.Dependency{{Step: prep.ID, Gate: scenario.WhileRunning}}
	prep.Binding.Readiness = contract.TaskLiveV1
	for _, steps := range [][]planner.ExecutionStep{{prep, load, fault, second}, {prep, second, step("extra", capability.HTTPTaskRef)}, {step("first", capability.HTTPLoadRef), load, fault}} {
		if _, err := r.Policies.executionPolicies(steps); !errors.Is(err, ErrUnsupportedPlan) {
			t.Fatalf("unsupported overlap admitted: %v", err)
		}
	}
}

func TestRegisteredRecoveryRequiresFrozenIdentity(t *testing.T) {
	ref := contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}
	policies, err := NewStepPolicies(map[contract.Ref]contract.Ref{ref: originalSteps.adapters[ref]})
	if err != nil {
		t.Fatal(err)
	}
	steps := frozenPolicyPlan{{ID: "record", Capability: ref, Binding: recoveryTestBinding()}}
	store := &trafficRecoveryFixture{}
	recovery := TrafficRecovery{Policies: policies, Store: store, Plans: steps}
	err = recovery.Sweep(t.Context(), []contract.RecoveryRun{{RunID: "run", PlanID: "plan", Status: "accepted", TerminalIncomplete: true}})
	if !errors.Is(err, ErrUnsupportedPlan) || store.finished || len(store.steps) > 0 {
		t.Fatalf("missing adapter was inferred from active registration: err=%v finished=%v", err, store.finished)
	}
}
