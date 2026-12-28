package contract

import (
	"encoding/json"
	"errors"
	"time"
)

// ErrIntentCommitUnknown indicates that an execution-intent write may have committed.
var ErrIntentCommitUnknown = errors.New("execution intent commit outcome unknown")

// SlotGroup describes one mandatory overlap stage. Members map step keys to
// their exact executor bindings. The live reservation never enters storage.
type SlotGroup struct {
	CooperativeStop bool           `json:"cooperative_stop,omitempty"`
	Stage           string         `json:"stage"`
	Leader          string         `json:"leader"`
	Members         map[string]Ref `json:"members"`
}

// OperationIntent is the actual intent saved by Runtime before calling Dispatcher.
type OperationIntent struct {
	SlotGroup        *SlotGroup        `json:"slot_group,omitempty"`
	ModelReservation *ModelReservation `json:"model_reservation,omitempty"`
	RunID            string            `json:"run_id"`
	StepKey          string            `json:"step_key"`
	AttemptID        string            `json:"attempt_id"`
	AttemptNo        int               `json:"attempt_no"`
	OperationID      string            `json:"operation_id"`
	ExternalKey      string            `json:"external_idempotency_key,omitempty"`
	Action           Action            `json:"action"`
	Provider         Ref               `json:"provider"`
	Executor         Ref               `json:"executor"`
	Binding          json.RawMessage   `json:"binding"`
	BindingDigest    string            `json:"binding_digest"`
	Payload          json.RawMessage   `json:"payload"`
	RecordedAt       time.Time         `json:"recorded_at"`
	Deadline         time.Time         `json:"deadline"`
}

// ModelReservation is identified by Run and first step. Both sides of a
// pair refer to the same reservation, each with its own call allowance.
type ModelReservation struct {
	FirstScore  string `json:"first_score,omitempty"`
	SecondScore string `json:"second_score,omitempty"`
	PerScore    int64  `json:"per_score,omitempty"`
	Scores      string `json:"scores,omitempty"`
	First       string `json:"first"`
	Second      string `json:"second,omitempty"`
	PerStep     int64  `json:"per_step"`
}
