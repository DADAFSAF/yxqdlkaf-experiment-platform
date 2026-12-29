package provider

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

type HTTPTask struct {
	Route config.HTTPTask
	HTTP  *executor.BoundHTTP
}

var taskID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
var errTaskReply = errors.New("unconfirmed HTTP task reply")

func (p HTTPTask) fields(raw executor.ProxyResponse, id, operation string, measurements ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if p.Route.Model != nil {
		optional := append([]string{"trace", "trace_id"}, measurements...)
		fields = objectFields(raw.Body, optional...)
	} else {
		fields = UniqueObjectFields(raw.Body)
	}
	var got string
	if raw.Status < 200 || raw.Status >= 300 || raw.Status == 206 || json.Unmarshal(fields[p.Route.Handle], &got) != nil || !taskID.MatchString(got) || id != "" && got != id {
		return nil, errTaskReply
	}
	if p.Route.Lookup != "" {
		var owner string
		if json.Unmarshal(fields[p.Route.RequestKey], &owner) != nil || owner != operation {
			return nil, errTaskReply
		}
	} else if got != operation {
		return nil, errTaskReply
	}
	return fields, nil
}

func (p HTTPTask) validateScore(op contract.OperationIntent, spec capability.HTTPTaskIntent) error {
	// A frozen scorer must never fall through to ordinary HTTP delivery
	// if its registered target no longer accepts scoring evidence.
	scoring := p.Route.Model != nil && p.Route.Model.ScoreInput
	reserved := op.ModelReservation != nil && op.ModelReservation.Scores != ""
	if scoring != reserved || reserved && op.ModelReservation.First != op.StepKey {
		return errors.New("scoring target or reservation mismatch")
	}
	if _, carriesEvidence := spec.Body["score_evidence"]; scoring || carriesEvidence {
		var source struct {
			ScoreFrom *struct {
				Step   string `json:"step"`
				Output string `json:"output"`
			} `json:"score_from"`
		}
		if json.Unmarshal(op.Binding, &source) != nil || (source.ScoreFrom != nil) != scoring {
			return errors.New("invalid frozen scoring source")
		}
		if scoring {
			if source.ScoreFrom.Output != "records" || source.ScoreFrom.Step == op.StepKey {
				return errors.New("invalid frozen scoring source")
			}
			var evidence contract.ScoreEvidence
			raw, e := json.Marshal(spec.Body["score_evidence"])
			if e != nil || json.Unmarshal(raw, &evidence) != nil || op.ModelReservation.Scores != evidence.Step || source.ScoreFrom.Step != evidence.Step || evidence.Attempt == op.AttemptID || evidence.Task == op.OperationID || evidence.Step == "" || evidence.Run != op.RunID || evidence.Attempt == "" || evidence.Task == "" || evidence.Records.Status != "available" || evidence.Records.Digest == "" {
				return errors.New("missing bound scoring evidence")
			}
		}
	}
	return nil
}

func (p HTTPTask) Start(ctx context.Context, c contract.StartCall) (contract.StartReceipt, error) {
	op := c.Intent
	var spec capability.HTTPTaskIntent
	if !taskID.MatchString(op.OperationID) || op.ExternalKey != op.OperationID || json.Unmarshal(op.Payload, &spec) != nil || spec.Path != p.Route.Start || spec.Key != p.Route.RequestKey || spec.Body[spec.Key] != op.OperationID {
		return c.RefusedAt(time.Now()), errors.New("invalid frozen HTTP task")
	}
	if err := p.validateScore(op, spec); err != nil {
		return c.RefusedAt(time.Now()), err
	}
	body, err := json.Marshal(spec.Body)
	if err != nil {
		return c.RefusedAt(time.Now()), err
	}
	receipt, raw, err := p.HTTP.StartTask(ctx, c, spec.Path, body)
	if err != nil {
		return receipt, err
	}
	fields, err := p.fields(raw, "", op.OperationID)
	if err != nil {
		return receipt, err
	}
	if err = json.Unmarshal(fields[p.Route.Handle], &receipt.Handle); err != nil {
		return receipt, errTaskReply
	}
	receipt.Delivery = contract.Dispatched
	return receipt, nil
}

func (p HTTPTask) Control(ctx context.Context, c contract.ControlCall) (reply contract.ControlReceipt, err error) {
	reply = contract.ControlReceipt{RequestID: c.RequestID, RunID: c.RunID, OperationID: c.OperationID, AttemptID: c.AttemptID, Action: c.Action, Delivery: contract.NotDispatched}
	defer func() {
		reply.ObservedAt = time.Now().UTC()
		if errors.Is(err, executor.ErrControlNotSent) || errors.Is(err, contract.ErrCredentialUnavailable) {
			reply.Delivery = contract.NotDispatched
		}
	}()
	if c.Action != contract.ActionInspect && c.Action != contract.ActionStop {
		return reply, errTaskReply
	}
	if !taskID.MatchString(c.OperationID) {
		return reply, errTaskReply
	}
	if p.Route.Lookup != "" && c.Handle == "lookup:"+c.OperationID {
		if c.Action != contract.ActionInspect {
			return reply, errTaskReply
		}
		reply.Delivery = contract.DispatchUnknown
		raw, e := p.HTTP.InspectGet(ctx, c, strings.Replace(p.Route.Lookup, "{operation}", c.OperationID, 1), nil)
		if e != nil {
			return reply, e
		}
		fields, e := p.fields(raw, "", c.OperationID)
		if e != nil {
			return reply, e
		}
		var handle string
		if json.Unmarshal(fields[p.Route.Handle], &handle) != nil {
			return reply, errTaskReply
		}
		reply.Snapshot = &contract.OperationSnapshot{ResolvedHandle: handle}
		reply.Delivery = contract.Dispatched
		return reply, nil
	}
	if !taskID.MatchString(c.Handle) || p.Route.Lookup == "" && c.Handle != c.OperationID {
		return reply, errors.New("wrong HTTP task owner")
	}
	path := func(template string) string { return strings.Replace(template, "{handle}", c.Handle, 1) }
	reply.Delivery = contract.DispatchUnknown
	if c.Action == contract.ActionStop {
		if p.Route.Stop == "" || p.Route.StopMethod == "" {
			reply.Delivery = contract.NotDispatched
			return reply, errors.New("HTTP task supports inspection only")
		}
		raw, e := p.HTTP.StopTask(ctx, c, p.Route.StopMethod, path(p.Route.Stop))
		if e != nil {
			return reply, e
		}
		if raw.Status != 204 {
			if _, e = p.fields(raw, c.Handle, c.OperationID); e != nil {
				return reply, e
			}
		}
		reply.Delivery = contract.Dispatched
		return reply, nil
	}
	var raw executor.ProxyResponse
	var e error
	if p.Route.InspectMethod == "POST" {
		body, _ := json.Marshal(map[string]string{p.Route.Handle: c.Handle})
		raw, e = p.HTTP.InspectPost(ctx, c, path(p.Route.Inspect), body)
	} else {
		raw, e = p.HTTP.InspectGet(ctx, c, path(p.Route.Inspect), nil)
	}
	if e != nil {
		return reply, e
	}
	// Only the original task inspection reads measurements. Ambiguous
	// metrics are missing individually, while control fields stay strict.
	fields, e := p.fields(raw, c.Handle, c.OperationID, "usage_complete",
		"real_model_calls", "total_tokens", "cost_usd_micros",
		"execution_ms", "queue_wait_ms", "mcp_calls")
	if e != nil {
		return reply, e
	}
	var state string
	if json.Unmarshal(fields[p.Route.Status], &state) != nil {
		return reply, errTaskReply
	}
	normalized := p.Route.States[state]
	if normalized == "" {
		return reply, errTaskReply
	}
	// Running tasks may omit the release flag. If supplied it must
	// explicitly be false before the observation can authorize control.
	release, present := fields[p.Route.Released]
	if normalized == "running" && present && string(release) != "false" {
		return reply, errTaskReply
	}
	snapshot := &contract.OperationSnapshot{RemoteStatus: normalized, Exited: normalized != "running"}
	if snapshot.Exited {
		// Exit and release are separate facts. Remember a confirmed exit even
		// when release is absent or malformed, so no later read triggers a stop.
		snapshot.Reclaimed = string(release) == "true"
		snapshot.CleanupPending = !snapshot.Reclaimed
	}
	// The registered target owns the cost policy. Drop the price before
	// projecting either usage or an alias in the generic evidence map.
	if p.Route.Model != nil && p.Route.Model.SimulatedCost {
		delete(fields, "cost_usd_micros")
	}
	evidence := map[string]json.RawMessage{}
	for key, field := range p.Route.Evidence {
		if value := fields[field]; len(value) > 0 && string(value) != "null" {
			evidence[key] = value
		}
	}
	if m := p.Route.Model; m != nil && snapshot.Reclaimed {
		snapshot.RemoteFacts = taskModelFacts(fields, FieldText(fields[p.Route.Handle]), m.Assertion)
	}
	if len(evidence) > 0 {
		if snapshot.RemoteFacts == nil {
			snapshot.RemoteFacts = &contract.RemoteFacts{}
		}
		snapshot.RemoteFacts.Evidence = &evidence
	}
	reply.Snapshot = snapshot
	reply.Delivery = contract.Dispatched
	return reply, nil
}
