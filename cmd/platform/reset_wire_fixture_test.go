package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

// InfraReset is bound to one machine action for both launch and result reads.
type InfraReset struct {
	transport *executor.BoundHTTP
	action    string
}

// MountCheck shares transport limits but accepts only the independent check.
func (p *InfraReset) MountCheck() *InfraReset {
	return &InfraReset{transport: p.transport, action: "check_mount"}
}

func NewInfraReset(origin string, pool *executor.StartPool) (*InfraReset, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
		return nil, errors.New("reset fixture requires loopback")
	}
	h, err := executor.NewOriginHTTP(origin, pool)
	if err != nil {
		return nil, err
	}
	return &InfraReset{transport: h, action: "reset"}, nil
}

var infraMachine = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// The Python endpoint returns exactly one key. In particular a duplicate
// run_id must not silently replace an earlier handle during JSON decoding.
var resetAccepted = regexp.MustCompile(`^\s*\{\s*"run_id"\s*:\s*"([0-9a-f]{32})"\s*\}\s*$`)

type resetRequest struct {
	Machine string `json:"machine_id"`
	Action  string `json:"action"`
}

func (p *InfraReset) Start(ctx context.Context, call contract.StartCall) (contract.StartReceipt, error) {
	op := call.Intent
	var request struct {
		resetRequest
		Parent string `json:"reset_handle"`
	}
	if op.Action != contract.ActionStart || json.Unmarshal(op.Payload, &request) != nil || request.Action != p.action || p.action == "check_mount" && !infraRunID.MatchString(request.Parent) || !infraMachine.MatchString(request.Machine) {
		return contract.StartReceipt{RequestID: call.RequestID, RunID: op.RunID, AttemptID: op.AttemptID, OperationID: op.OperationID, ObservedAt: time.Now().UTC(), Delivery: contract.NotDispatched}, errors.New("invalid reset operation")
	}
	body, err := json.Marshal(request.resetRequest)
	if err != nil {
		return contract.StartReceipt{}, err
	}
	receipt, response, err := p.transport.Submit(ctx, call, infraResetPath, body, func(ctx context.Context) error { return ctx.Err() })
	if err != nil {
		return receipt, err
	}
	match := resetAccepted.FindSubmatch(response.Body)
	if response.Status != http.StatusAccepted || match == nil || string(match[1]) == request.Parent {
		return receipt, errors.New("Infra reset acceptance unconfirmed")
	}
	receipt.Delivery = contract.Dispatched
	receipt.Handle = string(match[1])
	return receipt, nil
}

const infraResetPath = "/infra/api/deployment-machines/reset"

var infraRunID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Control reads the original task. Infra omits the action in results, so
// the route selects the result interpreter before any network call.
func (p *InfraReset) Control(ctx context.Context, c contract.ControlCall) (receipt contract.ControlReceipt, err error) {
	receipt = contract.ControlReceipt{RequestID: c.RequestID, RunID: c.RunID, AttemptID: c.AttemptID, OperationID: c.OperationID, Action: c.Action, Delivery: contract.NotDispatched}
	defer func() { receipt.ObservedAt = time.Now().UTC() }()
	var binding struct {
		Request struct {
			Machine contract.Ref `json:"machine"`
		} `json:"request"`
	}
	if c.Action != contract.ActionInspect || c.WaitFailure != "" || c.NormalStop || !infraRunID.MatchString(c.Handle) ||
		json.Unmarshal(c.Binding, &binding) != nil || !binding.Request.Machine.Valid() || !infraMachine.MatchString(binding.Request.Machine.ID) {
		return receipt, errors.New("invalid Infra reset query identity")
	}
	body, err := json.Marshal(struct {
		Machine string `json:"machine_id"`
		Action  string `json:"action"`
		Run     string `json:"run_id"`
	}{binding.Request.Machine.ID, "result", c.Handle})
	if err != nil {
		return receipt, err
	}
	receipt.Delivery = contract.DispatchUnknown
	res, err := p.transport.InspectPost(ctx, c, infraResetPath, body)
	if err != nil {
		return receipt, err
	}
	var mount *contract.MountObservation
	fields := uniqueObjectFields(res.Body)
	status, ok := resetStatus(fields)
	if p.action == "check_mount" && fieldText(fields["status"]) == "ready" {
		mount, ok = mountResult(fields)
		status = "ready"
	}
	if res.Status != http.StatusOK || !ok {
		return receipt, errors.New("unconfirmed Infra reset result")
	}
	receipt.Delivery = contract.Dispatched
	receipt.Snapshot = &contract.OperationSnapshot{RemoteStatus: status, Mount: mount}
	return receipt, nil
}

// Reject duplicate keys, conflicting failure metadata and mount results.
// Remote diagnostics may accompany failures but never enter the Run log.
func resetStatus(fields map[string]json.RawMessage) (string, bool) {
	status := fieldText(fields["status"])
	switch status {
	case "failed", "missing":
		for name := range fields {
			switch name {
			case "status", "reason", "remote_reason", "remote_call_id", "remote_exit_code", "remote_http_status", "remote_trace_id", "remote_span_id":
			default:
				return "", false
			}
		}
		return status, true
	case "ready", "pending":
		return status, len(fields) == 1
	}
	return "", false
}

var uniqueObjectFields = provider.UniqueObjectFields
var fieldText = provider.FieldText
