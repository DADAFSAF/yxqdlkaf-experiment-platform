package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

// ExecutionRouter is the Dispatcher entry point used by Runtime.
type ExecutionRouter interface {
	Start(context.Context, contract.StartCall) (contract.StartReceipt, error)
	Control(context.Context, contract.ControlCall) (contract.ControlReceipt, error)
}

// ExecutionLedger records immutable calls and their normalized results.
type ExecutionLedger interface {
	RecordCall(context.Context, contract.ExecutionCall) error
	RecordReceipt(context.Context, contract.ReceiptFact) error
	ConfirmReceipt(context.Context, contract.ReceiptFact) error
}

// DispatchOutcome returns the exact fact for possible storage retry. Runtime
// can react to the fact only after Stored is true.
type DispatchOutcome struct {
	// Receipt durability and tool success are independent. Never persist the
	// raw tool error, but retain it across an in-process storage retry.
	toolErr       error
	commitUnknown bool
	Process       contract.ProcessSession
	Load          contract.LoadStream
	Reservation   string
	Fact          contract.ReceiptFact
	Stored        bool
}

// RecordedDispatch runs the ordinary audited Runtime-to-Dispatcher path.
// The independent storage-outage stop path is handled separately.
type RecordedDispatch struct {
	Ledger ExecutionLedger
	Router ExecutionRouter
}

// Start records the internal call before forwarding the original start.
func (r RecordedDispatch) Start(ctx context.Context, call contract.StartCall) (DispatchOutcome, error) {
	if r.Ledger == nil || r.Router == nil {
		return DispatchOutcome{}, errors.New("recorded dispatch requires storage and dispatcher")
	}
	if call.Permit == nil {
		return DispatchOutcome{}, errors.New("start requires a live permit")
	}
	if err := call.Permit.Check(ctx, call.Identity()); err != nil {
		return DispatchOutcome{}, err
	}
	audit := call.ExecutionCall()
	if err := r.Ledger.RecordCall(ctx, audit); err != nil {
		return DispatchOutcome{}, err
	}
	// A successful write can race cancellation or evidence expiry.
	if err := call.Permit.Check(ctx, call.Identity()); err != nil {
		return r.refused(ctx, audit, err)
	}
	reply, err := r.Router.Start(ctx, call)
	fact := contract.ReceiptFact{Call: audit, ResultID: "returned", Delivery: reply.Delivery, StartHandle: reply.Handle, Software: reply.Software, Timing: reply.Timing,
		ObservedAt: reply.ObservedAt, ErrorCode: resultErrorCode(err)}
	out, storeErr := r.store(ctx, fact, err)
	out.Process = reply.Process
	out.Load = reply.Load
	out.Reservation = reply.Reservation
	return out, storeErr
}

// Control records an internal inspect or stop against the original operation.
func (r RecordedDispatch) Control(ctx context.Context, call contract.ControlCall) (DispatchOutcome, error) {
	if r.Ledger == nil || r.Router == nil {
		return DispatchOutcome{}, errors.New("recorded dispatch requires storage and dispatcher")
	}
	audit := call.ExecutionCall()
	if err := r.Ledger.RecordCall(ctx, audit); err != nil {
		return DispatchOutcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return r.refused(ctx, audit, err)
	}
	if !time.Now().Before(audit.Deadline) {
		return r.refused(ctx, audit, context.DeadlineExceeded)
	}
	reply, err := r.Router.Control(ctx, call)
	return r.store(ctx, controlFact(audit, reply, err), err)
}

// refused records non-delivery for this call only. The original operation
// can still be running, so this receipt contains no state or release proof.
func (r RecordedDispatch) refused(ctx context.Context, call contract.ExecutionCall, cause error) (DispatchOutcome, error) {
	return r.store(ctx, contract.ReceiptFact{Call: call, ResultID: "returned", Delivery: contract.NotDispatched, ObservedAt: time.Now().UTC(), ErrorCode: resultErrorCode(cause)}, cause)
}

type outageController interface {
	StopDuringOutage(context.Context, contract.ControlCall, contract.OperationIntent, contract.ReceiptFact) (contract.ControlReceipt, error)
}

type outageLedger interface {
	RecordOutageCall(context.Context, contract.ExecutionCall, time.Time) error
}

type unrecordedStop struct {
	attemptedAt time.Time
	fact        contract.ReceiptFact
}

// stopDuringOutage uses only a committed start receipt held by the live worker.
func (r RecordedDispatch) stopDuringOutage(ctx context.Context, call contract.ControlCall, intent contract.OperationIntent, original DispatchOutcome) (unrecordedStop, error) {
	router, ok := r.Router.(outageController)
	if !ok || !original.Stored || original.Fact.Delivery != contract.Dispatched || original.Fact.StartHandle != call.Handle {
		return unrecordedStop{}, errors.New("original committed start unavailable for outage stop")
	}
	now := time.Now().UTC()
	if !now.Before(call.Deadline) {
		return unrecordedStop{}, context.DeadlineExceeded
	}
	reply, err := router.StopDuringOutage(ctx, call, intent, original.Fact)
	return unrecordedStop{attemptedAt: now, fact: controlFact(call.ExecutionCall(), reply, err)}, err
}

// backfillStop records an earlier call and its exact receipt without routing it again.
func (r RecordedDispatch) backfillStop(ctx context.Context, stop unrecordedStop) error {
	if !stop.attemptedAt.IsZero() {
		ledger, ok := r.Ledger.(outageLedger)
		if !ok {
			return errors.New("outage call backfill is unavailable")
		}
		if err := ledger.RecordOutageCall(ctx, stop.fact.Call, stop.attemptedAt); err != nil && !errors.Is(err, persistence.ErrCallAlreadyRecorded) {
			return err
		}
	}
	return r.Ledger.RecordReceipt(ctx, stop.fact)
}

func controlFact(call contract.ExecutionCall, reply contract.ControlReceipt, err error) contract.ReceiptFact {
	code := resultErrorCode(err)
	if err == nil && reply.Snapshot != nil && reply.Snapshot.Exited && reply.Snapshot.Reclaimed {
		code = reply.Snapshot.ToolFailure.Code()
	}
	return contract.ReceiptFact{Call: call, ResultID: "returned", Delivery: reply.Delivery, Snapshot: reply.Snapshot,
		ObservedAt: reply.ObservedAt, ErrorCode: code}
}

func (r RecordedDispatch) store(ctx context.Context, fact contract.ReceiptFact, originalErr error) (DispatchOutcome, error) {
	return r.persist(ctx, DispatchOutcome{Fact: fact, toolErr: originalErr})
}

func (r RecordedDispatch) persist(ctx context.Context, outcome DispatchOutcome) (DispatchOutcome, error) {
	err := r.Ledger.RecordReceipt(ctx, outcome.Fact)
	outcome.commitUnknown = errors.Is(err, persistence.ErrExecutionWriteUnknown)
	outcome.Stored = err == nil
	if err != nil {
		return outcome, errors.Join(outcome.toolErr, err)
	}
	return outcome, outcome.toolErr
}

// Only fixed local codes can replace the generic non-delivery reason.
func notDispatchedCode(code, fallback string) string {
	switch code {
	case "namespace_unavailable", "image_unavailable", "credential_unavailable", "tool_unavailable", "tool_mismatch", "engine_unavailable", "deadline_exceeded", "canceled", "original_control_binding_unavailable":
		return code
	default:
		return fallback
	}
}

func resultErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, contract.ErrControlBindingUnavailable):
		return "original_control_binding_unavailable"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, ErrLaunchExpired):
		return "deadline_exceeded"
	case errors.Is(err, context.Canceled), errors.Is(err, ErrLaunchClosed):
		return "canceled"
	case errors.Is(err, contract.ErrCredentialUnavailable):
		return "credential_unavailable"
	case errors.Is(err, contract.ErrNamespaceUnavailable):
		return "namespace_unavailable"
	case errors.Is(err, contract.ErrImageUnavailable):
		return "image_unavailable"
	case errors.Is(err, contract.ErrToolMismatch):
		return "tool_mismatch"
	case errors.Is(err, contract.ErrToolUnavailable):
		return "tool_unavailable"
	case errors.Is(err, contract.ErrEngineUnavailable):
		return "engine_unavailable"
	default:
		return "execution_call_failed"
	}
}

// Confirm retries only the durability check for the exact returned fact. It
// does not send a new execution call or create an additional result.
func (r RecordedDispatch) Confirm(ctx context.Context, outcome DispatchOutcome) (DispatchOutcome, error) {
	if outcome.Stored {
		return outcome, nil
	}
	if r.Ledger == nil || outcome.Fact.ResultID == "" {
		return outcome, errors.New("no original receipt to confirm")
	}
	if err := r.Ledger.ConfirmReceipt(ctx, outcome.Fact); err != nil {
		return outcome, err
	}
	outcome.commitUnknown = false
	outcome.Stored = true
	return outcome, nil
}

// RetryReceipt reuses the exact recorded fact when its storage needs retrying.
// It never invokes Dispatcher.
func (r RecordedDispatch) RetryReceipt(ctx context.Context, outcome DispatchOutcome) (DispatchOutcome, error) {
	if outcome.Stored {
		return outcome, outcome.toolErr
	}
	if r.Ledger == nil || outcome.Fact.ResultID == "" {
		return outcome, errors.New("no original receipt to store")
	}
	if outcome.commitUnknown {
		confirmed, err := r.Confirm(ctx, outcome)
		if err == nil {
			return confirmed, outcome.toolErr
		}
		if !errors.Is(err, persistence.ErrReceiptMissing) {
			return outcome, errors.Join(outcome.toolErr, err)
		}
	}
	return r.persist(ctx, outcome)
}

// WithdrawReservation closes launch before returning unused stage capacity.
func (r RecordedDispatch) WithdrawReservation(gate *StartGate, owner contract.StartCall, token string) error {
	target, ok := r.Router.(contract.ReservationController)
	if !ok || gate == nil {
		return errors.New("reservation controller unavailable")
	}
	permit, ok := owner.Permit.(*startPermit)
	if !ok || permit.gate != gate || permit.identity != owner.Identity() {
		return ErrLaunchIdentity
	}
	gate.Withdraw(owner.RequestID)
	return target.WithdrawReservation(owner, token)
}
