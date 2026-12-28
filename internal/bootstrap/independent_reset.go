package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"reflect"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// Compare effective origins, including explicit default ports and IPv6 aliases.
func resetEndpoint(origin, credential string) string {
	u := contract.ParseHTTPEndpoint(origin)
	if u == nil || origin != u.Scheme+"://"+u.Host ||
		!taskField.MatchString(credential) || !strings.HasPrefix(credential, "PG_RESET_TOKEN_") || credential == "PG_RESET_TOKEN_" {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	addr, err := netip.ParseAddr(u.Hostname())
	if host == "" || u.Scheme != "https" && (err != nil || !addr.IsLoopback()) {
		return ""
	}
	if err == nil {
		host = addr.Unmap().String()
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	return u.Scheme + "://" + host + ":" + strings.TrimLeft(port, "0")
}

func registeredReset(route *contract.ResetRoute) bool {
	if route == nil || !route.Enabled || route.Provider != (contract.Ref{ID: "http-reset", Version: "v1"}) ||
		route.Executor != (contract.Ref{ID: "task-http", Version: "v1"}) || route.CredentialEnv == route.VerifierCredentialEnv {
		return false
	}
	task := resetEndpoint(route.Origin, route.CredentialEnv)
	verifier := resetEndpoint(route.VerifierOrigin, route.VerifierCredentialEnv)
	return task != "" && verifier != "" && task != verifier
}

// RequireIndependentReset preserves legacy history without allowing approvals
// or user-supplied fields to act as a tool registration.
func RequireIndependentReset(s *planner.PreviewService, enabled bool) {
	if !enabled {
		s.ResolveReset = nil
		return
	}
	resolve := s.ResolveReset
	if resolve == nil {
		return
	}
	s.ResolveReset = func(e planner.Execution, r scenario.ResetRequest) (*planner.ResetPlan, error) {
		p, err := resolve(e, r)
		if err != nil {
			return nil, err
		}
		if !usableReset(p) {
			return nil, &planner.RelationshipError{Step: r.Step, Field: "reset", Detail: "independent reset binding, verifier, credential or baseline unavailable"}
		}
		return p, nil
	}
}

func usableReset(p *planner.ResetPlan) bool {
	return p != nil && p.ExpectedMount != nil && p.ExpectedMount.RootUUID != "" && p.ExpectedMount.MountStatus != "non_lvm" && registeredReset(p.Route) && executor.CredentialAvailable(p.Route.CredentialEnv) && executor.CredentialAvailable(p.Route.VerifierCredentialEnv)
}

func matchesReset(settings config.PreviewSettings, e planner.Execution) bool {
	if !usableReset(e.Reset) || settings.Load == nil || settings.Load.Execution == nil {
		return false
	}
	load, err := configuredLoad(settings.Location, settings.Load)
	if err != nil {
		return false
	}
	current, err := (recordingDeployment{load: load}).resolveReset(e, e.Reset.Request)
	return err == nil && reflect.DeepEqual(current, e.Reset)
}

func verification(plan planner.Snapshot, run, operation string) provider.ResetVerification {
	ref := func(t planner.TargetIdentity) contract.Ref {
		return contract.Ref{ID: t.ResourceID, Version: t.Revision}
	}
	p := plan.Execution.Reset
	return provider.ResetVerification{Run: run, Operation: operation, PlanDigest: plan.Digest, Lease: ref(p.ExclusiveLease), Storage: ref(p.StorageClearance), Baseline: ref(p.Baseline)}
}

// BindIndependentReset shares one launch slot across approved tasks. Read-only
// verification has separate capacity, including while a send permit is held.
func BindIndependentReset(stage *runtime.ResetStage, runs persistence.Runs, settings config.PreviewSettings, pool *executor.StartPool) error {
	if settings.Load == nil || settings.Load.Execution == nil {
		return nil
	}
	clients := map[string]provider.ResetHTTP{}
	for _, t := range settings.Load.Targets {
		a := t.ResetApproval
		if a == nil || !registeredReset(a.Route) {
			continue
		}
		r := a.Route
		tasks, err := executor.NewTaskHTTP(r.Origin, pool, r.CredentialEnv, a.BindingSHA256)
		if err != nil {
			return err
		}
		verifier, err := executor.NewTaskHTTP(r.VerifierOrigin, pool, r.VerifierCredentialEnv, a.BindingSHA256)
		if err != nil {
			return err
		}
		clients[t.ID] = provider.ResetHTTP{Tasks: tasks, Verifier: verifier, Binding: a.BindingSHA256}
	}
	if len(clients) == 0 {
		return nil
	}
	resolve := func(plan planner.Snapshot) (provider.ResetHTTP, error) {
		if plan.Execution.Eligibility != planner.Executable || !matchesReset(settings, plan.Execution) {
			return provider.ResetHTTP{}, persistence.ErrResetPending
		}
		p := plan.Execution.Reset
		tool, ok := clients[p.Request.Target.ID]
		if !ok || tool.Binding != p.BindingSHA256 {
			return provider.ResetHTTP{}, persistence.ErrResetPending
		}
		tool.Machine, tool.Approval, tool.Scope = p.Request.Machine, p.Request.Approval, p.Request.Scope
		return tool, nil
	}
	stage.VerifySite = func(ctx context.Context, run string, plan planner.Snapshot, a contract.RecoveryAttempt) (contract.ResetClearance, error) {
		tool, err := resolve(plan)
		if err != nil {
			return contract.ResetClearance{}, err
		}
		return tool.Verify(ctx, verification(plan, run, a.OperationID))
	}
	stage.VerifyReadiness = func(ctx context.Context, t persistence.ResetTarget) (persistence.ResetReadiness, error) {
		plan, err := (persistence.Plans{DB: runs.DB}).Find(ctx, t.PlanID)
		if err != nil || plan.Digest != t.PlanDigest {
			return persistence.ResetReadiness{}, persistence.ErrResetPending
		}
		tool, err := resolve(plan)
		if err != nil {
			return persistence.ResetReadiness{}, err
		}
		v := verification(plan, t.RunID, t.MountOperation)
		v.ResetHandle, v.MountHandle, v.PriorProof = t.ResetHandle, t.MountHandle, t.PriorProof
		proof, err := tool.Verify(ctx, v)
		if err != nil {
			return persistence.ResetReadiness{}, err
		}
		return persistence.ResetReadiness{Target: t, Proof: proof.Proof, CheckedAt: proof.CheckedAt, ValidUntil: proof.ValidUntil, ContinuousBinding: true, ServicesReady: true}, nil
	}
	stage.Handoff = resetHandoff(runs, resolve)
	stage.Handoff.ObserveTarget = func(ctx context.Context, plan planner.Snapshot, op contract.OperationIntent, prior contract.ResetClearance) (contract.ResetClearance, error) {
		tool, err := resolve(plan)
		if err != nil {
			return contract.ResetClearance{}, err
		}
		var input struct {
			Parent string `json:"reset_handle"`
		}
		if json.Unmarshal(op.Payload, &input) != nil || input.Parent == "" {
			return contract.ResetClearance{}, persistence.ErrReceiptConflict
		}
		v := verification(plan, op.RunID, op.OperationID)
		v.ResetHandle, v.PriorProof, v.Observation = input.Parent, prior.Proof, plan.Execution.Reset.ExpectedMount
		return tool.Verify(ctx, v)
	}
	return nil
}

func resetHandoff(runs persistence.Runs, registered func(planner.Snapshot) (provider.ResetHTTP, error)) *runtime.ResetHandoff {
	resolve := func(plan planner.Snapshot, action string, impl, backend contract.Ref, binding json.RawMessage) (provider.ResetHTTP, error) {
		p := plan.Execution.Reset
		tool, err := registered(plan)
		if err != nil {
			return provider.ResetHTTP{}, err
		}
		expected, err := json.Marshal(p)
		if err != nil || !bytes.Equal(binding, expected) || p.Route.Provider != impl || p.Route.Executor != backend || action != "reset" && action != "check_mount" {
			return provider.ResetHTTP{}, persistence.ErrReceiptConflict
		}
		tool.Action = action
		return tool, nil
	}
	return &runtime.ResetHandoff{Runs: runs, Router: func(plan planner.Snapshot, action string, op contract.OperationIntent, ledger persistence.ResetLedger) (runtime.ExecutionRouter, error) {
		tool, err := resolve(plan, action, op.Provider, op.Executor, op.Binding)
		if err != nil {
			return nil, err
		}
		key := dispatch.Binding{Provider: op.Provider, Executor: op.Executor, Digest: op.BindingDigest}
		return dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{key: {Start: tool}}, func(ctx context.Context, actual contract.OperationIntent, audit contract.ExecutionCall) error {
			if !reflect.DeepEqual(actual, op) {
				return persistence.ErrReceiptConflict
			}
			return ledger.CheckPending(ctx, audit)
		}, nil)
	}, Inspector: func(plan planner.Snapshot, action string, c contract.ControlCall) (runtime.ExecutionRouter, error) {
		tool, err := resolve(plan, action, c.Provider, c.Executor, c.Binding)
		if err != nil {
			return nil, err
		}
		key := dispatch.Binding{Provider: c.Provider, Executor: c.Executor, Digest: c.BindingDigest}
		return dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{key: {Control: tool}}, nil, func(ctx context.Context, actual contract.ControlCall) error {
			if actual.Action != contract.ActionInspect || !reflect.DeepEqual(c, actual) {
				return persistence.ErrReceiptConflict
			}
			return runs.ValidateControlDispatch(ctx, actual)
		})
	}}
}
