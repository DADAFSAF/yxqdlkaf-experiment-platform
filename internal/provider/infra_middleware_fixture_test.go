package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

const (
	infraPreflight  = "middleware_preflight"
	infraDeployment = "middleware_deployment"
	deploymentPath  = "/infra/api/deployments"
)

var infraRunID = regexp.MustCompile("^[0-9a-f]{32}$")
var fieldText = FieldText
var uniqueObjectFields = UniqueObjectFields
var errInfraIdentity = errors.New("original Infra middleware operation not confirmed")

type MiddlewareIdentity = contract.MiddlewareIdentity

// MiddlewareLedger verifies the committed operation, original target and
// preflight output. Authorization is checked after queuing and at the send boundary.
type MiddlewareLedger interface {
	AuthorizeMiddleware(context.Context, contract.StartCall) (MiddlewareIdentity, error)
	OriginalMiddleware(context.Context, contract.ControlCall) (MiddlewareIdentity, error)
}

type InfraMiddleware struct {
	channel *executor.BoundHTTP
	ledger  MiddlewareLedger
}

func NewInfraMiddleware(origin string, pool *executor.StartPool, ledger MiddlewareLedger) (*InfraMiddleware, error) {
	if ledger == nil {
		return nil, errInfraIdentity
	}
	h, err := executor.NewOriginHTTP(origin, pool)
	if err != nil {
		return nil, err
	}
	return &InfraMiddleware{h, ledger}, nil
}

func middlewareValid(m MiddlewareIdentity) bool {
	if m.RequestKey == "" || len(m.Instances) == 0 || len(m.Instances) > 32 {
		return false
	}
	for i, v := range m.Instances {
		if v == "" || slices.Contains(m.Instances[:i], v) {
			return false
		}
	}
	switch m.Kind {
	case infraPreflight:
		return m.PreflightID == "" && m.PreflightKey == "" && m.Decision == ""
	case infraDeployment:
		return m.Decision == "executable" && infraRunID.MatchString(m.PreflightID) && m.PreflightID != m.Handle && m.PreflightKey != "" && m.RequestKey != m.PreflightKey
	}
	return false
}
func middlewarePath(m MiddlewareIdentity, op contract.OperationIntent) (string, error) {
	// Match Infra requestLimit: only preflight carries the full batch.
	limit := 8 << 10
	if m.Kind == infraPreflight {
		limit = 64 << 10
	}
	if len(op.Payload) > limit {
		return "", errors.New("Infra middleware request exceeds the route body limit")
	}
	fields := uniqueObjectFields(op.Payload)
	if !middlewareValid(m) || m.Handle != "" || op.Action != contract.ActionStart || op.ExternalKey != m.RequestKey || len(fields) != 2 || fieldText(fields["request_key"]) != m.RequestKey {
		return "", errInfraIdentity
	}
	if m.Kind == infraDeployment {
		if fieldText(fields["preflight_id"]) != m.PreflightID || !time.Now().Before(m.Expires) {
			return "", errInfraIdentity
		}
		return deploymentPath, nil
	}
	var instances []json.RawMessage
	if json.Unmarshal(fields["instances"], &instances) != nil || len(instances) != len(m.Instances) {
		return "", errInfraIdentity
	}
	for i, raw := range instances {
		item := uniqueObjectFields(raw)
		id := fieldText(item["instance_id"])
		if item["instance_id"] == nil {
			id = fieldText(item["type"])
		}
		if id != m.Instances[i] || fieldText(item["type"]) == "" || item["credential_bindings"] != nil || len(uniqueObjectFields(item["role_bindings"])) == 0 {
			return "", errInfraIdentity
		}
	}
	return "/infra/api/middleware/preflights", nil
}

func middlewareMatch(m MiddlewareIdentity, raw []byte) (string, string, error) {
	v := uniqueObjectFields(raw)
	id, status := fieldText(v["id"]), fieldText(v["status"])
	var ids []string
	if !middlewareValid(m) || !infraRunID.MatchString(id) || id == m.PreflightID || m.Handle != "" && id != m.Handle || fieldText(v["kind"]) != m.Kind ||
		fieldText(v["preflight_id"]) != m.PreflightID ||
		json.Unmarshal(uniqueObjectFields(v["scope"])["instance_ids"], &ids) != nil || !slices.Equal(ids, m.Instances) {
		return "", "", errInfraIdentity
	}
	switch status {
	case "queued", "running", "succeeded", "failed", "unknown", "interrupted", "skipped":
		return id, status, nil
	}
	return "", "", errInfraIdentity
}

func (p *InfraMiddleware) Start(ctx context.Context, call contract.StartCall) (contract.StartReceipt, error) {
	op := call.Intent
	rejected := contract.StartReceipt{RunID: op.RunID, OperationID: op.OperationID, AttemptID: op.AttemptID, RequestID: call.RequestID, Delivery: contract.NotDispatched, ObservedAt: time.Now().UTC()}
	original, err := p.ledger.AuthorizeMiddleware(ctx, call)
	if err != nil {
		return rejected, err
	}
	path, err := middlewarePath(original, op)
	if err != nil {
		return rejected, err
	}
	verify := func(ctx context.Context) error {
		current, err := p.ledger.AuthorizeMiddleware(ctx, call)
		if err != nil {
			return err
		}
		if route, err := middlewarePath(current, op); err != nil || route != path || !slices.Equal(current.Instances, original.Instances) || current.PlanDigest != original.PlanDigest || current.PreflightKey != original.PreflightKey || !current.Expires.Equal(original.Expires) {
			return errInfraIdentity
		}
		return ctx.Err()
	}
	if original.Kind == infraDeployment {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, original.Expires)
		defer cancel()
	}
	receipt, res, err := p.channel.SubmitChecked(ctx, call, path, op.Payload, verify, verify)
	if err != nil {
		return receipt, err
	}
	id, _, err := middlewareMatch(original, res.Body)
	if res.Status != http.StatusAccepted || err != nil {
		return receipt, errInfraIdentity
	}
	receipt.Handle, receipt.Delivery = id, contract.Dispatched
	return receipt, nil
}

// Control is query-only. A successful controller task is not proof of
// machine readiness, rollback or release of the target.
func (p *InfraMiddleware) Control(ctx context.Context, c contract.ControlCall) (contract.ControlReceipt, error) {
	out := contract.ControlReceipt{RequestID: c.RequestID, RunID: c.RunID, AttemptID: c.AttemptID, OperationID: c.OperationID, Action: c.Action, Delivery: contract.NotDispatched, ObservedAt: time.Now().UTC()}
	if c.Action != contract.ActionInspect || c.WaitFailure != "" || c.NormalStop || !infraRunID.MatchString(c.Handle) {
		return out, errInfraIdentity
	}
	original, err := p.ledger.OriginalMiddleware(ctx, c)
	if err != nil {
		return out, err
	}
	if !middlewareValid(original) || original.Handle != c.Handle {
		return out, errInfraIdentity
	}
	out.Delivery = contract.DispatchUnknown
	res, err := p.channel.InspectGet(ctx, c, deploymentPath+"/"+c.Handle, url.Values{"type": {"middleware"}})
	out.ObservedAt = time.Now().UTC()
	if err != nil {
		return out, err
	}
	_, status, err := middlewareMatch(original, res.Body)
	if res.Status != http.StatusOK || err != nil {
		return out, errInfraIdentity
	}
	out.Delivery = contract.Dispatched
	exited := status == "succeeded" || status == "failed" || status == "skipped"
	out.Snapshot = &contract.OperationSnapshot{RemoteStatus: status, CleanupPending: exited, Exited: exited}
	if original.Kind == infraPreflight && status == "succeeded" {
		out.Snapshot.Preflight = middlewareAssessment(original, res.Body)
	} else if original.Kind == infraDeployment {
		out.Snapshot.MiddlewareEvidence = deploymentEvidence(original, res.Body, status)
	}
	return out, nil
}

// Preserve the controller's decision separately from its task status. The
// launch path rechecks expiry even if the observation was valid at read time.
func middlewareAssessment(m MiddlewareIdentity, raw []byte) *contract.PreflightObservation {
	fact := &contract.PreflightObservation{ID: m.Handle, Decision: "unconfirmed"}
	plan := uniqueObjectFields(uniqueObjectFields(raw)["plan"])
	if fieldText(plan["format"]) != "middleware_batch" {
		return fact
	}
	groups := uniqueObjectFields(plan["instances"])
	if len(groups) != len(m.Instances) {
		return fact
	}
	for _, id := range m.Instances {
		if len(uniqueObjectFields(groups[id])) == 0 {
			return fact
		}
	}
	switch decision := fieldText(plan["decision"]); decision {
	case "blocked", "no_change":
		fact.Decision = decision
	case "executable":
		var epoch int64
		var order []string
		if json.Unmarshal(plan["expires_epoch"], &epoch) != nil || epoch <= 0 || json.Unmarshal(plan["execution_order"], &order) != nil || len(order) != len(groups) {
			return fact
		}
		for _, id := range order {
			if groups[id] == nil {
				return fact
			}
			delete(groups, id)
		}
		fact.PlanDigest = middlewarePlanDigest(m, uniqueObjectFields(raw)["plan"])
		if fact.PlanDigest == "" {
			return fact
		}
		fact.Decision, fact.ExpiresEpoch = decision, epoch
	}
	return fact
}

type resetTestPermit struct{ deadline time.Time }

func (p resetTestPermit) Deadline() time.Time                               { return p.deadline }
func (resetTestPermit) Done() <-chan struct{}                               { return nil }
func (resetTestPermit) Check(context.Context, contract.StartIdentity) error { return nil }
func (resetTestPermit) Claim(context.Context, contract.StartIdentity) error { return nil }
func (resetTestPermit) LaunchAtBoundary(_ context.Context, _ contract.StartIdentity, f func() error) error {
	return f()
}
