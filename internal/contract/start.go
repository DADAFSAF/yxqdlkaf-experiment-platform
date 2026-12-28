package contract

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"
)

// StartPermit is checked by Executor after acquiring its execution slot.
// Claim consumes one authorization; cancellation can still prevent the actual send.
type StartPermit interface {
	Check(context.Context, StartIdentity) error
	Claim(context.Context, StartIdentity) error
	Done() <-chan struct{}
	Deadline() time.Time
}

// LaunchBoundary serializes entry to a native launch with withdrawal of its permit.
// The callback must be limited to entering the external operation.
type LaunchBoundary interface {
	LaunchAtBoundary(context.Context, StartIdentity, func() error) error
}

// StartCall ties a committed start intent to one internal execution request.
type StartCall struct {
	Reservation string `json:"-"`
	RequestID   string
	Intent      OperationIntent
	Permit      StartPermit
}

// StartIdentity scopes a launch permit to its original internal call.
type StartIdentity struct {
	ModelReservationHash [sha256.Size]byte
	GroupHash            [sha256.Size]byte
	Reservation          string
	RequestID            string
	RunID                string
	StepKey              string
	AttemptID            string
	OperationID          string
	ExternalKey          string
	BindingDigest        string
	Provider             Ref
	Executor             Ref
	Deadline             time.Time
	BindingHash          [sha256.Size]byte
	PayloadHash          [sha256.Size]byte
}

// Identity returns the exact identity of this start call.
func (c StartCall) Identity() StartIdentity {
	group, _ := json.Marshal(c.Intent.SlotGroup)
	var modelHash [sha256.Size]byte
	if c.Intent.ModelReservation != nil {
		raw, _ := json.Marshal(c.Intent.ModelReservation)
		modelHash = sha256.Sum256(raw)
	}
	return StartIdentity{ModelReservationHash: modelHash, GroupHash: sha256.Sum256(group), Reservation: c.Reservation, RequestID: c.RequestID, RunID: c.Intent.RunID, StepKey: c.Intent.StepKey,
		AttemptID: c.Intent.AttemptID, OperationID: c.Intent.OperationID, ExternalKey: c.Intent.ExternalKey, BindingDigest: c.Intent.BindingDigest,
		Provider: c.Intent.Provider, Executor: c.Intent.Executor, Deadline: c.Intent.Deadline,
		BindingHash: sha256.Sum256(c.Intent.Binding), PayloadHash: sha256.Sum256(c.Intent.Payload)}
}

// RefusedAt records a local rejection at the time of the decision. It never
// supplies execution timings or a tool observation for an unstarted call.
func (c StartCall) RefusedAt(at time.Time) StartReceipt {
	return StartReceipt{
		RequestID: c.RequestID, RunID: c.Intent.RunID, AttemptID: c.Intent.AttemptID,
		OperationID: c.Intent.OperationID, Delivery: NotDispatched, ObservedAt: at.UTC(),
	}
}

// Delivery describes evidence about whether a launch crossed the execution boundary.
type Delivery string

const (
	// NotDispatched confirms the external launch was never entered.
	NotDispatched Delivery = "not_dispatched"
	// DispatchUnknown means the launch may have crossed the boundary.
	DispatchUnknown Delivery = "unknown"
	// Dispatched means a handle or authoritative acceptance was received.
	Dispatched Delivery = "dispatched"
)

// ToolRelease separates the registered release from evidence for this attempt.
// An empty observed value means the software did not provide a verifiable version.
type ToolRelease struct {
	Expected       string `json:"expected,omitempty"`
	Observed       string `json:"observed,omitempty"`
	Source         string `json:"source,omitempty"`
	ArtifactSHA256 string `json:"artifact_sha256,omitempty"`
}

// LaunchTiming records only stages actually entered. ObservedAt on the
// enclosing receipt timestamps completion, including timeouts.
type LaunchTiming struct {
	WaitingAt  time.Time `json:"waiting_at,omitzero"`
	AcquiredAt time.Time `json:"acquired_at,omitzero"`
	ClaimedAt  time.Time `json:"claimed_at,omitzero"`
}

// StartReceipt reports a delivery fact for the original request and operation.
type StartReceipt struct {
	Timing   LaunchTiming   `json:"launch_timing,omitzero"`
	Software ToolRelease    `json:"software,omitzero"`
	Process  ProcessSession `json:"-"`
	// Load is an ephemeral observation stream, never a persisted receipt fact.
	Load        LoadStream `json:"-"`
	Reservation string     `json:"-"`
	RequestID   string
	RunID       string
	AttemptID   string
	OperationID string
	Delivery    Delivery
	Handle      string
	ObservedAt  time.Time
}

// ProcessSession is local to one acknowledged launch. It cannot start, inspect
// or stop a tool, and is never restored from a durable receipt.
type ProcessSession interface {
	Wait(context.Context) error
	ReleaseOutputs() error
	Retire()
}

// ReservationController withdraws unused capacity without sending a tool command.
type ReservationController interface{ WithdrawReservation(StartCall, string) error }
