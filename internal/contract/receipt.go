package contract

import "time"

// ExecutionCall identifies a single internal call distinct from the original operation.
type ExecutionCall struct {
	NormalStop    bool      `json:"normal_stop,omitempty"`
	RequestID     string    `json:"request_id"`
	RunID         string    `json:"run_id"`
	StepKey       string    `json:"step_key"`
	AttemptID     string    `json:"attempt_id"`
	OperationID   string    `json:"operation_id"`
	Action        Action    `json:"action"`
	Provider      Ref       `json:"provider"`
	Executor      Ref       `json:"executor"`
	BindingDigest string    `json:"binding_digest"`
	Handle        string    `json:"handle,omitempty"`
	Deadline      time.Time `json:"deadline"`
	WaitFailure   string    `json:"wait_failure,omitempty"`
}

// ExecutionCall returns the audit identity of a start request.
func (c StartCall) ExecutionCall() ExecutionCall {
	intent := c.Intent
	// The live permit can expire before the step, e.g. when readiness evidence expires.
	deadline := intent.Deadline
	if c.Permit != nil {
		deadline = c.Permit.Deadline()
	}
	return ExecutionCall{RequestID: c.RequestID, RunID: intent.RunID, StepKey: intent.StepKey, AttemptID: intent.AttemptID,
		OperationID: intent.OperationID, Action: intent.Action, Provider: intent.Provider, Executor: intent.Executor,
		BindingDigest: intent.BindingDigest, Deadline: deadline}
}

// ExecutionCall returns the audit identity of an existing-operation control request.
func (c ControlCall) ExecutionCall() ExecutionCall {
	return ExecutionCall{RequestID: c.RequestID, RunID: c.RunID, StepKey: c.StepKey, AttemptID: c.AttemptID,
		OperationID: c.OperationID, Action: c.Action, Provider: c.Provider, Executor: c.Executor,
		BindingDigest: c.BindingDigest, Handle: c.Handle, Deadline: c.Deadline, NormalStop: c.NormalStop, WaitFailure: c.WaitFailure}
}

// ReceiptFact is one normalized fact for a previously recorded call. ResultID
// identifies this specific fact, such as a local timeout or a later provider return.
type ReceiptFact struct {
	Call        ExecutionCall      `json:"call"`
	ResultID    string             `json:"result_id"`
	Delivery    Delivery           `json:"delivery"`
	StartHandle string             `json:"start_handle,omitempty"`
	Snapshot    *OperationSnapshot `json:"snapshot,omitempty"`
	ErrorCode   string             `json:"error_code,omitempty"`
	ObservedAt  time.Time          `json:"observed_at"`
}
