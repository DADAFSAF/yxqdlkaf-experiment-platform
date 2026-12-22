package contract

import "time"

// LoadOrigin identifies the one local metric stream bound to a committed start.
// Source identifies the Infra registration and its exact revision.
type LoadOrigin struct {
	RunID, StepKey, AttemptID, OperationID string
	Source                                 Ref
	Method, Endpoint, Metric               string
}

// LoadObservation is a closed half-open interval. Unknown coverage must never
// be presented as a measured zero or used to establish readiness.
type LoadObservation struct {
	Origin                 LoadOrigin
	Start, End, ReceivedAt time.Time
	Starts, Dropped        int64
	Responses, Failed      int64
	Covered                bool
}

// LoadStream is owned by a single start. Done invalidates live use.
// Windows buffered before a clean close are still historical evidence.
type LoadStream interface {
	Windows() <-chan LoadObservation
	Done() <-chan struct{}
	Err() error
}
