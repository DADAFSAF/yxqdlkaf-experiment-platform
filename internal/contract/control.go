package contract

import (
	"encoding/json"
	"time"
)

// CaptureOpenV1 observes a live recorder with its declared output open for capture.
const CaptureOpenV1 = "capture_open_v1"

// HarnessRunningV1 requires a confirmed running observation of the original task.
const HarnessRunningV1 = "harness_running_v1"

// HarnessLiveV1 additionally requires continuous running observations within three seconds.
const HarnessLiveV1 = "harness_live_v1"

// ControlCall is a read or stop of a specific original operation. Deadline is
// the current control budget, which can outlive the ordinary start cutoff.
type ControlCall struct {
	NormalStop    bool // Request cooperative completion, never force termination.
	RequestID     string
	RunID         string
	StepKey       string
	AttemptID     string
	OperationID   string
	Action        Action
	Provider      Ref
	Executor      Ref
	BindingDigest string
	Binding       json.RawMessage
	Handle        string
	Deadline      time.Time
	WaitFailure   string // Local failure prompting stop, independent of the eventual remote outcome.
}

// ControlReceipt records what is known after this call, separately from whether
// the original operation has exited and actually been reclaimed.
type ControlReceipt struct {
	RequestID   string
	RunID       string
	AttemptID   string
	OperationID string
	Action      Action
	Delivery    Delivery
	ObservedAt  time.Time
	Snapshot    *OperationSnapshot
}

// OperationSnapshot carries normalized process facts. ExitCode is only present
// once an exit has been observed. Reclaimed requires verified resource cleanup.
type OperationSnapshot struct {
	MiddlewareEvidence string                `json:",omitempty"`
	Preflight          *PreflightObservation `json:",omitempty"`
	Mount              *MountObservation     `json:",omitempty"`
	// ProxyRuleMatchedAt records the positive read before a delete, even
	// if the delete response itself is lost.
	ProxyRuleMatchedAt *time.Time `json:",omitempty"`
	OutputPresent      bool       `json:",omitempty"`
	Exited             bool
	Reclaimed          bool
	ExitCode           *int
	CleanupPending     bool
	RemoteStatus       string       `json:",omitempty"`
	RemoteFacts        *RemoteFacts `json:",omitempty"`
}

// RemoteFacts contains allowlisted observations from a remote task result.
// Missing numeric values remain absent, including when other counters are known.
type RemoteFacts struct {
	TraceID              string          `json:"trace_id,omitempty"`
	Records              *RecordEvidence `json:"records,omitempty"`
	QueueWaitMS          *int64          `json:"queue_wait_ms,omitempty"`
	ExecutionMS          *int64          `json:"execution_ms,omitempty"`
	ModelCalls           *int64          `json:"real_model_calls,omitempty"`
	MCPCalls             *int64          `json:"mcp_calls,omitempty"`
	WorkerExitConfirmed  *bool           `json:"worker_exit_confirmed,omitempty"`
	RemoteExecutionState string          `json:"remote_execution_state,omitempty"`
}

// PreflightObservation is an Infra decision, never a deployment permit.
type PreflightObservation struct {
	PlanDigest   string `json:"plan_digest,omitempty"`
	ID           string `json:"id"`
	Decision     string `json:"decision"`
	ExpiresEpoch int64  `json:"expires_epoch,omitempty"`
}

// MountObservation retains only the independent Infra probe facts.
// A snapshot alone never grants permission to release the target.
type MountObservation struct {
	CheckedAt time.Time `json:"checked_at"`
	Status    string    `json:"status"`
	Health    string    `json:"health"`
	RootLVM   bool      `json:"root_lvm"`
	RootUUID  string    `json:"root_uuid,omitempty"`
}
