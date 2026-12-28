package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	harness "github.com/DADAFSAF/yxqdlkaf-agent-harness/clients/go"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// HarnessExecution is the Executor channel for the original registered service.
type HarnessExecution interface {
	Submit(context.Context, contract.StartCall, harness.SubmitRequest) (harness.Task, contract.Delivery, error)
	Get(context.Context, string) (harness.Task, error)
	Cancel(context.Context, string) (harness.Task, error)
}

// Harness maps status and identity without putting result or trace bodies into the ledger.
type Harness struct{ Executor HarnessExecution }

// ErrHarnessObservationUnavailable allows another read of the same task within budget.
var ErrHarnessObservationUnavailable = errors.New("Harness task observation temporarily unavailable")

func (h Harness) Start(ctx context.Context, call contract.StartCall) (contract.StartReceipt, error) {
	intent := call.Intent
	reply := contract.StartReceipt{RequestID: call.RequestID, RunID: intent.RunID, AttemptID: intent.AttemptID,
		OperationID: intent.OperationID, Delivery: contract.NotDispatched}
	receipt, err := h.start(ctx, call, reply)
	receipt.ObservedAt = time.Now().UTC()
	return receipt, err
}

func (h Harness) start(ctx context.Context, call contract.StartCall, reply contract.StartReceipt) (contract.StartReceipt, error) {
	var intent capability.HarnessTaskIntent
	if h.Executor == nil || json.Unmarshal(call.Intent.Payload, &intent) != nil || intent.ProfileRef == "" || !capability.ValidHarnessBudget(intent.Mode, intent.Budget) {
		return reply, errors.New("invalid frozen Harness task intent")
	}
	var fields map[string]any
	if len(intent.Input) > 0 {
		fields = make(map[string]any, len(intent.Input))
		for name, raw := range intent.Input {
			var value any
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(&value); err != nil {
				return reply, err
			}
			fields[name] = value
		}
	}
	task, delivery, err := h.Executor.Submit(ctx, call, harness.SubmitRequest{
		ProfileRef: intent.ProfileRef, ExecutionMode: intent.Mode, Input: fields, Budget: intent.Budget,
	})
	reply.Delivery, reply.Handle = delivery, task.RunID
	return reply, err
}

func (h Harness) Control(ctx context.Context, call contract.ControlCall) (contract.ControlReceipt, error) {
	reply := contract.ControlReceipt{RequestID: call.RequestID, RunID: call.RunID, AttemptID: call.AttemptID,
		OperationID: call.OperationID, Action: call.Action, Delivery: contract.NotDispatched}
	receipt, err := h.control(ctx, call, reply)
	receipt.ObservedAt = time.Now().UTC()
	return receipt, err
}

func (h Harness) control(ctx context.Context, call contract.ControlCall, reply contract.ControlReceipt) (contract.ControlReceipt, error) {
	if h.Executor == nil || call.Handle == "" {
		return reply, errors.New("Harness control requires the original task handle")
	}
	var task harness.Task
	var err error
	switch call.Action {
	case contract.ActionInspect:
		task, err = h.Executor.Get(ctx, call.Handle)
	case contract.ActionStop:
		task, err = h.Executor.Cancel(ctx, call.Handle)
	default:
		return reply, errors.New("unsupported Harness control action")
	}
	if err != nil || task.RunID != call.Handle {
		reply.Delivery = contract.DispatchUnknown
		var api *harness.APIError
		if call.Action == contract.ActionInspect && (errors.Is(err, context.DeadlineExceeded) ||
			errors.As(err, &api) && (api.StatusCode == 429 || api.StatusCode >= 500)) {
			return reply, errors.Join(ErrHarnessObservationUnavailable, err)
		}
		return reply, errors.Join(errors.New("original Harness task response unconfirmed"), err)
	}
	reply.Delivery = contract.Dispatched
	status := task.Status
	switch status {
	case "queued", "running", "cancel_requested", "needs_reconciliation", "succeeded", "failed", "cancelled", "timed_out":
	default:
		status = "unknown"
	}
	terminal := call.Action == contract.ActionInspect && task.Terminal()
	var facts *contract.RemoteFacts
	var cleanupPending bool
	if terminal {
		fields := uniqueObjectFields(task.Result)
		if len(task.Result) > 0 && !validHarnessFields(fields) {
			cleanupPending = true
		} else {
			facts, cleanupPending = projectHarnessFacts(fields)
			var binding struct {
				Assertion *contract.RecordAssertion `json:"record_assertion"`
			}
			if json.Unmarshal(call.Binding, &binding) == nil && binding.Assertion != nil {
				if facts == nil {
					facts = &contract.RemoteFacts{}
				}
				facts.Records = projectRecordEvidence(fields, call.Handle, *binding.Assertion)
			}
		}
		if id := harnessTraceID(task.Trace); id != "" {
			if facts == nil {
				facts = &contract.RemoteFacts{}
			}
			facts.TraceID = id
		}
	}
	reply.Snapshot = &contract.OperationSnapshot{RemoteStatus: status, Exited: terminal,
		Reclaimed: terminal && !cleanupPending, CleanupPending: cleanupPending, RemoteFacts: facts}
	return reply, nil
}

// Keep a missing legacy exit flag distinct from a supplied but unusable observation.
func validHarnessFields(fields map[string]json.RawMessage) bool {
	for k := range fields {
		for _, name := range []string{"worker_exit_confirmed", "remote_execution_state"} {
			if k != name && strings.EqualFold(k, name) {
				return false
			}
		}
	}
	return fields != nil
}

func projectHarnessFacts(fields map[string]json.RawMessage) (*contract.RemoteFacts, bool) {
	facts := contract.RemoteFacts{
		QueueWaitMS: harnessCount(fields["queue_wait_ms"]),
		ExecutionMS: harnessCount(fields["execution_ms"]),
		ModelCalls:  harnessCount(fields["real_model_calls"]),
		MCPCalls:    harnessCount(fields["mcp_calls"]),
	}
	pending := false
	if value, present := fields["worker_exit_confirmed"]; present {
		var exit *bool
		if json.Unmarshal(value, &exit) == nil {
			facts.WorkerExitConfirmed = exit
		}
		pending = exit == nil || !*exit
	}
	if len(fields["remote_execution_state"]) != 0 {
		var state string
		if err := json.Unmarshal(fields["remote_execution_state"], &state); err != nil || state != "confirmed" {
			facts.RemoteExecutionState = "unconfirmed"
		} else {
			facts.RemoteExecutionState = state
		}
	}
	if facts == (contract.RemoteFacts{}) {
		return nil, pending
	}
	return &facts, pending || facts.RemoteExecutionState == "unconfirmed"
}

func harnessCount(raw json.RawMessage) *int64 {
	var value *int64
	if err := json.Unmarshal(raw, &value); err != nil || value == nil || *value < 0 {
		return nil
	}
	return value
}

func harnessTraceID(raw json.RawMessage) string {
	fields := uniqueObjectFields(raw)
	for key := range fields {
		if key != "trace_id" && strings.EqualFold(key, "trace_id") {
			return ""
		}
	}
	id := fieldText(fields["trace_id"])
	if len(id) != 32 || id == "00000000000000000000000000000000" {
		return ""
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'f' || c >= '0' && c <= '9') {
			return ""
		}
	}
	return id
}
