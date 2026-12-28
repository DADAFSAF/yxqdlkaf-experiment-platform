package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

// ResetHTTP speaks the independent, conditional task protocol. The caller
// selects exactly one frozen target and action, never a caller-supplied URL.
type ResetHTTP struct {
	Tasks, Verifier          *executor.BoundHTTP
	Machine, Approval, Scope contract.Ref
	Binding, Action          string
}

var errResetReply = errors.New("independent reset identity or evidence unconfirmed")

func (p ResetHTTP) request(run, op, action string) map[string]any {
	return map[string]any{"run_id": run, "operation_id": op, "action": action,
		"machine_id": p.Machine.ID, "machine_version": p.Machine.Version, "binding_sha256": p.Binding,
		"approval": p.Approval, "scope": p.Scope}
}

func resetResponse(raw executor.ProxyResponse, code int, request map[string]any) (map[string]json.RawMessage, error) {
	if raw.Status != code {
		return nil, errResetReply
	}
	fields := UniqueObjectFields(raw.Body)
	for _, k := range []string{"run_id", "operation_id", "action", "machine_id", "machine_version", "binding_sha256", "handle", "reset_handle", "plan_digest"} {
		if required, ok := request[k].(string); ok && (required == "" || FieldText(fields[k]) != required) {
			return nil, errResetReply
		}
	}
	// Minimal replies may omit these references. An explicit echo must
	// identify the same approval and evidence, even on a 202 response.
	for _, key := range []string{"approval", "scope", "lease", "baseline", "storage", "prior_proof"} {
		if ref, sent := request[key].(contract.Ref); sent && fields[key] != nil && !matchesResetRef(fields[key], ref) {
			return nil, errResetReply
		}
	}
	if permit, sent := request["clearance"].(contract.ResetClearance); sent && fields["clearance"] != nil && !matchesResetClearance(fields["clearance"], permit) {
		return nil, errResetReply
	}
	if request["action"] == "reset" && (fields["mount_status"] != nil || fields["root_lvm"] != nil || fields["root_uuid"] != nil || fields["health"] != nil) {
		return nil, errResetReply
	}
	return fields, nil
}

func matchesResetRef(raw json.RawMessage, ref contract.Ref) bool {
	fields := UniqueObjectFields(raw)
	return FieldText(fields["id"]) == ref.ID && FieldText(fields["version"]) == ref.Version && ref.Valid()
}

func matchesResetClearance(raw json.RawMessage, expected contract.ResetClearance) bool {
	fields := UniqueObjectFields(raw)
	var checked, expires time.Time
	return matchesResetRef(fields["proof"], expected.Proof) &&
		FieldText(fields["run_id"]) == expected.RunID && FieldText(fields["plan_digest"]) == expected.PlanDigest &&
		FieldText(fields["binding_sha256"]) == expected.BindingSHA256 &&
		json.Unmarshal(fields["checked_at"], &checked) == nil && checked.Equal(expected.CheckedAt) &&
		json.Unmarshal(fields["valid_until"], &expires) == nil && expires.Equal(expected.ValidUntil)
}

func (p ResetHTTP) Start(ctx context.Context, c contract.StartCall) (contract.StartReceipt, error) {
	op := c.Intent
	var input struct {
		Machine   string                  `json:"machine_id"`
		Action    string                  `json:"action"`
		Parent    string                  `json:"reset_handle"`
		Clearance contract.ResetClearance `json:"clearance"`
	}
	if op.Action != contract.ActionStart || !taskID.MatchString(op.OperationID) || json.Unmarshal(op.Payload, &input) != nil || input.Machine != p.Machine.ID || input.Action != p.Action {
		return c.RefusedAt(time.Now()), errResetReply
	}
	req := p.request(op.RunID, op.OperationID, p.Action)
	req["deadline"] = op.Deadline.UTC()
	switch p.Action {
	case "reset":
		if input.Clearance.BindingSHA256 != p.Binding || input.Clearance.RunID != op.RunID || !input.Clearance.Proof.Valid() {
			return c.RefusedAt(time.Now()), errResetReply
		}
		req["clearance"] = input.Clearance
	case "check_mount":
		if !taskID.MatchString(input.Parent) {
			return c.RefusedAt(time.Now()), errResetReply
		}
		req["reset_handle"] = input.Parent
	default:
		return c.RefusedAt(time.Now()), errResetReply
	}
	body, err := json.Marshal(req)
	if err != nil {
		return c.RefusedAt(time.Now()), err
	}
	receipt, raw, err := p.Tasks.StartTask(ctx, c, "/v1/tasks", body)
	if err != nil {
		return receipt, err
	}
	fields, err := resetResponse(raw, http.StatusAccepted, req)
	handle := FieldText(fields["handle"])
	if err != nil || !taskID.MatchString(handle) || handle == input.Parent {
		return receipt, errResetReply
	}
	receipt.Delivery, receipt.Handle = contract.Dispatched, handle
	return receipt, nil
}

func (p ResetHTTP) Control(ctx context.Context, c contract.ControlCall) (out contract.ControlReceipt, err error) {
	out = contract.ControlReceipt{RequestID: c.RequestID, RunID: c.RunID, OperationID: c.OperationID, AttemptID: c.AttemptID, Action: c.Action, Delivery: contract.NotDispatched}
	defer func() { out.ObservedAt = time.Now().UTC() }()
	if c.Action != contract.ActionInspect || !taskID.MatchString(c.Handle) || (p.Action != "reset" && p.Action != "check_mount") {
		return out, errResetReply
	}
	req := p.request(c.RunID, c.OperationID, p.Action)
	req["handle"] = c.Handle
	body, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	out.Delivery = contract.DispatchUnknown
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	raw, err := p.Tasks.InspectPost(ctx, c, "/v1/tasks/inspect", body)
	if err != nil {
		if errors.Is(err, executor.ErrControlNotSent) || errors.Is(err, contract.ErrCredentialUnavailable) {
			out.Delivery = contract.NotDispatched
		}
		return out, err
	}
	fields, err := resetResponse(raw, http.StatusOK, req)
	if err != nil {
		return out, err
	}
	s := &contract.OperationSnapshot{RemoteStatus: FieldText(fields["status"])}
	switch s.RemoteStatus {
	case "pending", "failed", "missing":
	case "ready":
		if p.Action == "check_mount" {
			m := &contract.MountObservation{Status: FieldText(fields["mount_status"]), RootUUID: FieldText(fields["root_uuid"]), Health: FieldText(fields["health"]), RootLVM: string(fields["root_lvm"]) == "true"}
			if json.Unmarshal(fields["checked_at"], &m.CheckedAt) != nil || m.CheckedAt.IsZero() || m.RootUUID == "" || m.Status == "" || m.Health == "" {
				return out, errResetReply
			}
			s.Mount = m
		}
	default:
		return out, errResetReply
	}
	out.Delivery, out.Snapshot = contract.Dispatched, s
	return out, nil
}

// ResetVerification carries only the facts needed for the independent check.
// The proof issuer must bind the request to a continuous exclusive lease.
type ResetVerification struct {
	Observation                                          *contract.ResetBaseline
	Run, Operation, PlanDigest, ResetHandle, MountHandle string
	Lease, Baseline, Storage                             contract.Ref
	PriorProof                                           contract.Ref
}

func (p ResetHTTP) Verify(ctx context.Context, v ResetVerification) (contract.ResetClearance, error) {
	var proof contract.ResetClearance
	action := "clearance"
	required := []string{"continuous_binding", "exclusive", "storage_isolated", "writers_stopped"}
	if v.Observation != nil {
		if v.MountHandle != "" || !taskID.MatchString(v.ResetHandle) || !v.PriorProof.Valid() {
			return proof, errResetReply
		}
		action = "observe_target"
		required = []string{"continuous_binding", "services_ready", "baseline_matches", "root_lvm"}
	} else if v.MountHandle != "" || v.ResetHandle != "" || v.PriorProof != (contract.Ref{}) {
		// A partial readiness request must never fall back to site clearance.
		if !taskID.MatchString(v.MountHandle) || !taskID.MatchString(v.ResetHandle) || v.MountHandle == v.ResetHandle || !v.PriorProof.Valid() {
			return proof, errResetReply
		}
		action = "readiness"
		required = []string{"continuous_binding", "services_ready", "baseline_matches"}
	}
	req := p.request(v.Run, v.Operation, action)
	req["plan_digest"], req["lease"], req["baseline"], req["storage"] = v.PlanDigest, v.Lease, v.Baseline, v.Storage
	if action == "observe_target" {
		req["reset_handle"], req["prior_proof"] = v.ResetHandle, v.PriorProof
	}
	if action == "readiness" {
		req["reset_handle"], req["handle"], req["prior_proof"] = v.ResetHandle, v.MountHandle, v.PriorProof
	}
	body, err := json.Marshal(req)
	if err != nil {
		return proof, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	query := contract.ControlCall{RunID: v.Run, OperationID: v.Operation, Action: contract.ActionInspect, Handle: v.Operation, Deadline: deadline}
	started := time.Now().UTC().Truncate(time.Microsecond)
	raw, err := p.Verifier.InspectPost(ctx, query, "/v1/verify", body)
	if err != nil {
		return proof, err
	}
	fields, err := resetResponse(raw, http.StatusOK, req)
	if err != nil {
		return proof, err
	}
	if b := v.Observation; b != nil && (fields["handle"] != nil || FieldText(fields["health"]) != "healthy" || FieldText(fields["root_uuid"]) != b.RootUUID || FieldText(fields["mount_status"]) != b.MountStatus) {
		return proof, errResetReply
	}
	for _, name := range required {
		if string(fields[name]) != "true" {
			return proof, errResetReply
		}
	}
	proof = contract.ResetClearance{RunID: v.Run, PlanDigest: v.PlanDigest, BindingSHA256: p.Binding,
		Proof: contract.Ref{ID: FieldText(fields["proof_id"]), Version: FieldText(fields["proof_version"])}}
	if !proof.Proof.Valid() || proof.Proof == v.PriorProof || json.Unmarshal(fields["checked_at"], &proof.CheckedAt) != nil ||
		json.Unmarshal(fields["valid_until"], &proof.ValidUntil) != nil || proof.CheckedAt.Before(started) || proof.CheckedAt.After(time.Now()) || !proof.ValidUntil.After(time.Now()) {
		return contract.ResetClearance{}, errResetReply
	}
	return proof, nil
}
