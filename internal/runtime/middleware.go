package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// ErrMiddlewareUnconfirmed keeps the Run isolated when the original operation
// cannot be identified or its observation has not been durably recorded.
var ErrMiddlewareUnconfirmed = errors.New("original middleware operation not confirmed")

// InspectMiddleware issues exactly one read against the stored operation.
// A successful controller task is not authority to release the machine.
func (r RecordedDispatch) InspectMiddleware(ctx context.Context, a contract.RecoveryAttempt) (*contract.OperationSnapshot, error) {
	if a.OperationType != "start" || a.Provider.ID != contract.MiddlewareProvider || !recordedHandle(a) || a.Reclaimed {
		return nil, ErrMiddlewareUnconfirmed
	}
	read, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	deadline, _ := read.Deadline()
	reply, err := r.Control(read, contract.ControlCall{
		RequestID: recordingID(), RunID: a.RunID, StepKey: a.StepKey, AttemptID: a.AttemptID, OperationID: a.OperationID,
		Action: contract.ActionInspect, Provider: a.Provider, Executor: a.Executor, BindingDigest: a.BindingDigest,
		Binding: a.Binding, Handle: a.Handle, Deadline: deadline,
	})
	if !reply.Stored && reply.Fact.ResultID != "" {
		reply, err = r.RetryReceipt(ctx, reply)
	}
	if err != nil || !reply.Stored || reply.Fact.Delivery != contract.Dispatched || reply.Fact.Snapshot == nil || reply.Fact.Snapshot.Reclaimed {
		return nil, errors.Join(ErrMiddlewareUnconfirmed, err)
	}
	return reply.Fact.Snapshot, nil
}

// MiddlewareConfirmation derives the confirmation body only during the
// original live handoff. It never accepts a caller-selected preflight ID.
// Dispatcher and Provider independently check the committed decision again.
func (c ConfirmedIntent) MiddlewareConfirmation(a contract.RecoveryAttempt, s *contract.OperationSnapshot, key string) (json.RawMessage, time.Time, error) {
	op := c.operation
	if key == "" || op.ExternalKey == "" || key == op.ExternalKey || !recordedHandle(a) || a.Reclaimed || a.OperationType != "start" ||
		op.Provider.ID != contract.MiddlewareProvider || op.RunID != a.RunID || op.StepKey != a.StepKey || op.AttemptID != a.AttemptID || op.OperationID != a.OperationID ||
		op.Provider != a.Provider || op.Executor != a.Executor || op.BindingDigest != a.BindingDigest {
		return nil, time.Time{}, ErrMiddlewareUnconfirmed
	}
	if s == nil || !s.Exited || s.RemoteStatus != "succeeded" || s.Preflight == nil || s.Preflight.ID != a.Handle || s.Preflight.Decision != "executable" {
		return nil, time.Time{}, ErrMiddlewareUnconfirmed
	}
	until := time.Unix(s.Preflight.ExpiresEpoch, 0).UTC()
	if !time.Now().Before(until) {
		return nil, time.Time{}, ErrMiddlewareUnconfirmed
	}
	body, err := json.Marshal(struct {
		Key       string `json:"request_key"`
		Preflight string `json:"preflight_id"`
	}{key, a.Handle})
	return body, until, err
}

func hasMiddlewareAttempt(run contract.RecoveryRun) bool {
	for _, a := range run.Attempts {
		if a.Provider.ID == contract.MiddlewareProvider {
			return true
		}
	}
	return false
}

// A restart can only observe. Never convert a successful preflight into a
// deployment or a completed deployment into proof of physical release.
func (r TrafficRecovery) recoverMiddleware(ctx context.Context, run contract.RecoveryRun, plan planner.Snapshot, operation string) error {
	store, ok := r.Store.(interface {
		MarkReview(context.Context, string) error
	})
	if !ok || run.OpenRecoveryCase || !run.TerminalIncomplete || plan.ID != run.PlanID {
		return ErrMiddlewareUnconfirmed
	}
	if err := store.MarkReview(ctx, run.RunID); err != nil {
		return err
	}
	steps := plan.Execution.Steps
	if len(steps) != 2 || steps[0].Capability.ID != "infra.middleware.preflight" || steps[1].Capability.ID != "infra.middleware.deploy" {
		return ErrMiddlewareUnconfirmed
	}
	var selected contract.RecoveryAttempt
	seen := map[string]bool{}
	for _, a := range run.Attempts {
		if a.RunID != run.RunID || a.Provider.ID != contract.MiddlewareProvider || a.IdentityConflict || seen[a.StepKey] || a.StepKey != steps[0].ID && a.StepKey != steps[1].ID {
			return ErrMiddlewareUnconfirmed
		}
		seen[a.StepKey] = true
		if operation != "" && a.OperationID != operation {
			continue
		}
		if selected.StepKey == "" || a.StepKey == steps[1].ID {
			selected = a
		}
	}
	if !recordedHandle(selected) {
		return ErrMiddlewareUnconfirmed
	}
	_, err := r.Dispatch.InspectMiddleware(ctx, selected)
	return err
}

type middlewareHandoff struct {
	original ConfirmedIntent
	attempt  contract.RecoveryAttempt
	snapshot *contract.OperationSnapshot
}

// The scheduler serializes this pair through the committed success dependency.
// Only this live worker holds the original confirmation. Recovery cannot resume it.
func (r *TrafficRuntime) executeMiddleware(ctx context.Context, op contract.OperationIntent, control *trafficRunControl, result *persistence.TrafficCompletion) error {
	op.ExternalKey = op.OperationID
	var target struct {
		Instances json.RawMessage `json:"instances"`
		Parent    string          `json:"preflight_step"`
	}
	if json.Unmarshal(op.Payload, &target) != nil {
		return ErrMiddlewareUnconfirmed
	}
	var expiry time.Time
	var err error
	if target.Parent == "" {
		if len(target.Instances) == 0 || control.middleware != nil {
			return ErrMiddlewareUnconfirmed
		}
		op.Payload, err = json.Marshal(struct {
			Key       string          `json:"request_key"`
			Instances json.RawMessage `json:"instances"`
		}{op.ExternalKey, target.Instances})
	} else {
		h := control.middleware
		if h == nil || h.attempt.StepKey != target.Parent {
			return ErrMiddlewareUnconfirmed
		}
		op.Payload, expiry, err = h.original.MiddlewareConfirmation(h.attempt, h.snapshot, op.ExternalKey)
	}
	if err != nil {
		return err
	}
	h, err := PrepareIntent(ctx, r.Lifecycle, r.Store, op, nil)
	if err != nil {
		return err
	}
	if err = h.Persist(ctx); err != nil && !errors.Is(err, contract.ErrIntentCommitUnknown) {
		return err
	}
	original, err := h.Confirm(ctx)
	if err != nil {
		return err
	}
	started, _, err := r.launchConfirmed(ctx, op, original, control, expiry)
	if err != nil {
		return err
	}
	reader, ok := r.Store.(interface {
		RecoveryAttempts(context.Context, string) ([]contract.RecoveryAttempt, error)
	})
	if !ok {
		return ErrMiddlewareUnconfirmed
	}
	attempts, err := reader.RecoveryAttempts(ctx, op.RunID)
	if err != nil {
		return err
	}
	for _, a := range attempts {
		if a.OperationID != op.OperationID || a.AttemptID != op.AttemptID || a.Handle != started.Fact.StartHandle {
			continue
		}
		for {
			s, err := r.Dispatch.InspectMiddleware(ctx, a)
			if err != nil {
				return err
			}
			if s.Exited {
				if target.Parent != "" {
					return errors.New("Infra deployment ended without independent site release evidence")
				}
				if s.Preflight == nil || s.Preflight.Decision != "executable" {
					return errors.New("Infra preflight did not authorize deployment")
				}
				control.middleware = &middlewareHandoff{original, a, s}
				result.AttemptID = op.AttemptID
				result.MiddlewarePreflight = a.Handle
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	return ErrMiddlewareUnconfirmed
}
