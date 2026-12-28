package runtime

import (
	"context"
	"encoding/json"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// A frozen capability version selects both the live and recovery behavior.
// No mutable registry or fallback to the current deployment's default tool.
type stepPolicy struct {
	lookupByOperation bool
	validateLink      func([]planner.ExecutionStep, planner.ExecutionStep, planner.ExecutionStep) bool
	// The source owns the observation protocol. A dependent may require a
	// specific source adapter to prevent substituting readiness for evidence.
	sustain        func(context.Context, RecordedDispatch, *trafficRunControl, planner.ExecutionStep, planner.ExecutionStep) (sustainedLink, error)
	requiredSource contract.Ref
	exclusive      string
	remote         func(*TrafficRuntime, context.Context, contract.OperationIntent, DispatchOutcome, *persistence.TrafficCompletion, *trafficRunControl) error
	bind           func(json.RawMessage, map[string]contract.Ref) ([]byte, error)
	bindScore      func(json.RawMessage, contract.ScoreEvidence) ([]byte, error)
	identify       func(*contract.OperationIntent) error

	prepared func(*TrafficRuntime, context.Context, contract.OperationIntent, *IntentHandoff, *trafficRunControl, planner.ExecutionStep, *persistence.TrafficCompletion) error

	native            nativePolicy
	recoverStep       func(TrafficRecovery, context.Context, contract.RecoveryAttempt, planner.ExecutionStep, *persistence.TrafficCompletion, bool) error
	replay            bool
	publicationReview bool
}

type nativePolicy struct {
	collect                  func(*TrafficRuntime, context.Context, nativeOutput) error
	interrupted              string
	keepOnCancel             bool
	retainRecoveredWorkspace bool
	wait                     func(*TrafficRuntime, context.Context, contract.ProcessSession, contract.OperationIntent, contract.LoadStream, *trafficRunControl) error
	failure                  func(error) string
}

// StepPolicies is assembled once. Copy the caller's bindings so neither the
// current catalog nor a changed default can redirect an in-flight operation.
type StepPolicies struct {
	adapters        map[contract.Ref]contract.Ref
	implementations map[contract.Ref]stepPolicy
}

func NewStepPolicies(bindings map[contract.Ref]contract.Ref) (StepPolicies, error) {
	t := StepPolicies{adapters: make(map[contract.Ref]contract.Ref, len(bindings))}
	for ref, key := range bindings {
		if !ref.Valid() || contract.RetiredCapability(ref.ID) {
			return StepPolicies{}, ErrUnsupportedPlan
		}
		if _, ok := adapterPolicies[key]; !ok {
			return StepPolicies{}, ErrUnsupportedPlan
		}
		if original, ok := originalSteps.adapters[ref]; ok && original != key {
			return StepPolicies{}, ErrUnsupportedPlan
		}
		t.adapters[ref] = key
	}
	return t, nil
}
func (t StepPolicies) policyFor(step planner.ExecutionStep) (stepPolicy, error) {
	if t.adapters == nil {
		t = originalSteps
	}
	key, ok := t.adapters[step.Capability]
	if !ok || step.AdapterContract != key || retiredTool(step.Binding) {
		return stepPolicy{}, ErrUnsupportedPlan
	}
	implementations := t.implementations
	if implementations == nil {
		implementations = adapterPolicies
	}
	policy, ok := implementations[key]
	if !ok {
		return stepPolicy{}, ErrUnsupportedPlan
	}
	return policy, nil
}

// Check the entire plan before any sibling, reset or recovery action.
func (t StepPolicies) executionPolicies(steps []planner.ExecutionStep) (bool, error) {
	if len(steps) == 0 {
		return false, ErrUnsupportedPlan
	}
	replay := false
	for _, step := range steps {
		policy, err := t.policyFor(step)
		if err != nil {
			return false, err
		}
		replay = replay || policy.replay
	}
	if _, err := t.sustainedPair(steps); err != nil {
		return false, err
	}
	return replay, nil
}

func recoverMeasuredLoad(r TrafficRecovery, ctx context.Context, a contract.RecoveryAttempt, s planner.ExecutionStep, c *persistence.TrafficCompletion, _ bool) error {
	if !a.Reclaimed || a.ToolFailure.Code() != "" {
		return r.recoverAttempt(ctx, a, c)
	}
	c.FailureCode = "recovery_result_unconfirmed"
	if err := r.recoverLoadSummary(ctx, a, s, c); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.releaseOriginal(a)
}

func recoverIntervention(r TrafficRecovery, ctx context.Context, a contract.RecoveryAttempt, s planner.ExecutionStep, c *persistence.TrafficCompletion, _ bool) error {
	if confirmedNonDelivery(a) {
		return r.recoverAttempt(ctx, a, c)
	}
	return r.recoverLatency(ctx, s, a, c)
}

// Check the entire batch before any strategy contacts a tool or releases a
// workspace. Reset and mount are separate operations with their own bindings.
func validateRecoveryBindings(run contract.RecoveryRun, steps []planner.ExecutionStep) error {
	bindings := make(map[string]planner.ExecutionBinding, len(steps))
	for _, s := range steps {
		if _, duplicate := bindings[s.ID]; duplicate || s.ID == "" {
			return persistence.ErrReceiptConflict
		}
		bindings[s.ID] = s.Binding
	}
	attempts, operations := map[string]bool{}, map[string]bool{}
	for _, a := range run.Attempts {
		if a.RunID != run.RunID || a.IdentityConflict {
			return persistence.ErrReceiptConflict
		}
		if a.OperationType == "reset" || a.OperationType == "check_mount" {
			continue
		}
		// An intent without a dispatched operation can still be closed.
		if a.AttemptID == "" || attempts[a.AttemptID] || a.OperationID != "" && operations[a.OperationID] {
			return persistence.ErrReceiptConflict
		}
		attempts[a.AttemptID] = true
		operations[a.OperationID] = true
		b, ok := bindings[a.StepKey]
		if !ok || a.OperationType != "start" || a.BindingDigest == "" || a.BindingDigest != b.ContractDigest ||
			!a.Provider.Valid() || a.Provider != b.ProviderImplementation || !a.Executor.Valid() || a.Executor != b.ExecutorImplementation {
			return persistence.ErrReceiptConflict
		}
		delete(bindings, a.StepKey)
	}
	return nil
}
