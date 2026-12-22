package contract

import (
	"encoding/json"
	"time"
)

// RecoveryAttempt records the original committed attempt for reconciliation.
type RecoveryAttempt struct {
	OperationType    string
	RunID            string
	StepKey          string
	AttemptID        string
	OperationID      string
	Status           string
	Provider         Ref
	Executor         Ref
	BindingDigest    string
	Binding          json.RawMessage
	Handle           string
	Deadline         time.Time
	IdentityConflict bool
	StartRecorded    bool
	NotDispatched    bool
	Reclaimed        bool
	WaitFailure      string
}

// RecoveryRun is a Run with unresolved execution, release or anomaly records.
type RecoveryRun struct {
	RunID               string
	PlanID              string
	Status              string
	TerminalIncomplete  bool
	UnreleasedResources bool
	UnreleasedInputs    bool
	OpenRecoveryCase    bool
	Attempts            []RecoveryAttempt
}
