package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

var ErrProxyRemovalPending = errors.New("original creation and subsequent proxy rule absence not yet verified")

// BindLatencyRule pins the rule before PrepareIntent. No retry allocates a
// different rule or converts a desired address into a confirmed handle.
func BindLatencyRule(op *contract.OperationIntent) error {
	var intent capability.LatencyIntent
	if op == nil || op.Action != contract.ActionStart || op.Provider.ID != capability.ToxiproxyImplementation ||
		op.Executor.ID != capability.ProxyExecutor || op.BindingDigest == "" || op.OperationID == "" || op.AttemptID == "" ||
		op.RunID == "" || op.StepKey == "" || json.Unmarshal(op.Payload, &intent) != nil || intent.LatencyMS < 1 {
		return errors.New("invalid original latency operation")
	}
	key := capability.LatencyRule((contract.StartCall{Intent: *op}).ExecutionCall(), intent.LatencyMS)
	if op.ExternalKey != "" && op.ExternalKey != key {
		return errors.New("latency rule identity changed")
	}
	op.ExternalKey = key
	return nil
}

// RemoveLatency attempts cleanup even when the create acknowledgement is
// missing. Only a fresh inspection committed after creation permits recovery.
func (d RecordedDispatch) RemoveLatency(ctx context.Context, op contract.OperationIntent, deadline time.Time) (time.Time, error) {
	return d.removeLatency(ctx, op, deadline, d.Control)
}

func (d RecordedDispatch) removeLatency(ctx context.Context, op contract.OperationIntent, deadline time.Time, stopOriginal func(context.Context, contract.ControlCall) (DispatchOutcome, error)) (time.Time, error) {
	store, ok := d.Ledger.(interface {
		RecordProxyRemoval(context.Context, contract.ExecutionCall, func([]persistence.ProxyEvent) (string, error)) error
	})
	if !ok || op.ExternalKey == "" || BindLatencyRule(&op) != nil {
		return time.Time{}, ErrProxyRemovalPending
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	control := func(action contract.Action) (DispatchOutcome, error) {
		send := d.Control
		if action == contract.ActionStop {
			send = stopOriginal
		}
		reply, err := send(ctx, contract.ControlCall{RequestID: recordingID(), RunID: op.RunID, StepKey: op.StepKey,
			AttemptID: op.AttemptID, OperationID: op.OperationID, Action: action, Provider: op.Provider, Executor: op.Executor,
			BindingDigest: op.BindingDigest, Binding: op.Binding, Handle: op.ExternalKey, Deadline: deadline, CleanupDeadline: deadline})
		if !reply.Stored && reply.Fact.ResultID != "" && errors.Is(err, persistence.ErrExecutionWriteUnknown) {
			// Resolve the original receipt without another external request.
			confirmed, checkErr := d.Confirm(ctx, reply)
			if checkErr == nil && confirmed.Fact.ErrorCode == "" {
				return confirmed, nil
			}
			return confirmed, errors.Join(err, checkErr)
		}
		return reply, err
	}
	stop, stopErr := control(contract.ActionStop)
	if !stop.Stored || (stopErr != nil && stop.Fact.Snapshot == nil) {
		return time.Time{}, errors.Join(ErrProxyRemovalPending, stopErr)
	}
	// Even if DELETE lost its response, a later read can establish absence.
	observation, err := control(contract.ActionInspect)
	if err != nil || !observation.Stored || observation.Fact.Snapshot == nil || observation.Fact.Snapshot.RemoteStatus != capability.ProxyRuleAbsent {
		return time.Time{}, errors.Join(ErrProxyRemovalPending, stopErr, err)
	}
	check := observation.Fact.Call
	decide := func(events []persistence.ProxyEvent) (string, error) { return orderedRemoval(events, check) }
	err = store.RecordProxyRemoval(ctx, check, decide)
	if errors.Is(err, persistence.ErrExecutionWriteUnknown) {
		err = store.RecordProxyRemoval(ctx, check, decide)
	}
	if err != nil {
		return time.Time{}, errors.Join(err, stopErr)
	}
	return time.Now().UTC(), nil
}

// A positively matched rule before DELETE is also proof the one permitted
// create landed. Neither a missing rule before creation nor a late reply to
// an earlier inspection can serve as the final absence observation.
func orderedRemoval(events []persistence.ProxyEvent, check contract.ExecutionCall) (string, error) {
	// The same request ID or handle is insufficient. A late receipt must
	// repeat its own earlier call, even when another inspection is in flight.
	issued := make(map[string]contract.ExecutionCall)
	check = proxyAuditCall(check)
	var start, creation, inspection string
	var absent bool
	for _, event := range events {
		if call := event.Call; call != nil {
			_, duplicate := issued[call.RequestID]
			if event.Fact != nil || duplicate || call.RequestID == "" || !sameProxyOperation(*call, check) {
				return "", ErrProxyRemovalPending
			}
			issued[call.RequestID] = proxyAuditCall(*call)
			inspection, absent = "", false
			if call.Action == contract.ActionStart {
				if start != "" {
					return "", ErrProxyRemovalPending
				}
				start = call.RequestID
			}
			if creation != "" && call.Action == contract.ActionInspect && issued[call.RequestID] == check {
				inspection = call.RequestID
			}
			continue
		}
		f := event.Fact
		if f == nil || start == "" || f.Call.RequestID == "" || issued[f.Call.RequestID] != proxyAuditCall(f.Call) {
			return "", ErrProxyRemovalPending
		}
		if s := f.Snapshot; s != nil && s.ProxyRuleMatchedAt != nil && !s.ProxyRuleMatchedAt.IsZero() && f.Call.Handle == check.Handle &&
			(f.Call.Action == contract.ActionStop || f.Call.Action == contract.ActionInspect) {
			creation, inspection, absent = f.Call.RequestID, "", false
			continue
		}
		if f.Delivery != contract.Dispatched || f.ErrorCode != "" {
			continue
		}
		if f.Call.Action == contract.ActionStart && f.Call.RequestID == start && f.StartHandle == check.Handle {
			if creation == "" {
				creation = start
			}
			continue
		}
		if f.Snapshot == nil || f.Call.Handle != check.Handle {
			continue
		}
		switch f.Snapshot.RemoteStatus {
		case capability.ProxyRulePresent:
			creation, inspection, absent = f.Call.RequestID, "", false
		case capability.ProxyRuleAbsent:
			if inspection != "" && inspection == f.Call.RequestID && f.Call.Action == contract.ActionInspect {
				absent = true
			}
		}
	}
	if !absent || creation == "" {
		return "", ErrProxyRemovalPending
	}
	return creation, nil
}

func sameProxyOperation(call, check contract.ExecutionCall) bool {
	return call.RunID == check.RunID && call.StepKey == check.StepKey && call.AttemptID == check.AttemptID &&
		call.OperationID == check.OperationID && call.BindingDigest == check.BindingDigest &&
		call.Provider == check.Provider && call.Executor == check.Executor && call.Tool == check.Tool &&
		(call.Action == contract.ActionStart && call.Handle == "" ||
			(call.Action == contract.ActionInspect || call.Action == contract.ActionStop) && call.Handle == check.Handle)
}

// JSON round trips preserve instants but drop Go's monotonic clock reading.
func proxyAuditCall(call contract.ExecutionCall) contract.ExecutionCall {
	call.Deadline = call.Deadline.UTC()
	call.CleanupDeadline = call.CleanupDeadline.UTC()
	return call
}
