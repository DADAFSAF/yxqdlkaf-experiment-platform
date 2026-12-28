package contract

import (
	"encoding/json"
	"errors"
	"time"
)

// These sentinels identify failures before execution. Their wrapped errors
// may contain host paths or network details and must remain private.
var (
	ErrCredentialUnavailable = errors.New("execution credential unavailable")
	ErrNamespaceUnavailable  = errors.New("workload namespace unavailable")
	ErrImageUnavailable      = errors.New("preloaded workload image unavailable")
	ErrToolUnavailable       = errors.New("execution tool unavailable")
	ErrToolMismatch          = errors.New("execution tool does not match the frozen binding")
	ErrEngineUnavailable     = errors.New("execution engine unavailable")
)

// ErrControlBindingUnavailable identifies an absent original control route.
var ErrControlBindingUnavailable = errors.New("original provider and executor control contract not available")

// CaptureOpenV1 observes a live recorder with its declared output open for capture.
const CaptureOpenV1 = "capture_open_v1"

// TaskRunningV1 requires a committed running inspection of the original HTTP task.
const TaskRunningV1 = "task_running_v1"

// TaskLiveV1 requires periodically renewed observations until the child finishes.
const TaskLiveV1 = "task_live_v1"

// HarnessRunningV1 requires a confirmed running observation of the original task.
const HarnessRunningV1 = "harness_running_v1"

// HarnessLiveV1 additionally requires continuous running observations within three seconds.
const HarnessLiveV1 = "harness_live_v1"

// ControlCall is a read or stop of a specific original operation. Deadline is
// the current control budget, which can outlive the ordinary start cutoff.
type ControlCall struct {
	RecoveryID      string // Only for a separate post-terminal check of the original task.
	NormalStop      bool   // Request cooperative completion, never force termination.
	RequestID       string
	RunID           string
	StepKey         string
	AttemptID       string
	OperationID     string
	Action          Action
	Provider        Ref
	Executor        Ref
	BindingDigest   string
	Binding         json.RawMessage
	Handle          string
	Deadline        time.Time
	CleanupDeadline time.Time // Fixed outer budget for automatic cleanup, absent on ordinary calls.
	WaitFailure     string    // Local failure prompting stop, independent of the eventual remote outcome.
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

// ToolFailure contains public, terminal tool diagnostics only. Delivery,
// ownership and release must be established independently.
type ToolFailure string

const (
	MissingImage      ToolFailure = "image_unavailable"
	MissingDependency ToolFailure = "tool_dependency_unavailable"
	ScriptException   ToolFailure = "script_exception"
)

func (f ToolFailure) Code() string {
	switch f {
	case MissingImage, MissingDependency, ScriptException:
		return string(f)
	default:
		return ""
	}
}

// OperationSnapshot carries normalized process facts. ExitCode is only present
// once an exit has been observed. Reclaimed requires verified resource cleanup.
type OperationSnapshot struct {
	ToolFailure        ToolFailure           `json:"tool_failure,omitempty"`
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
	ResolvedHandle     string       `json:"resolved_handle,omitempty"`
	RemoteStatus       string       `json:",omitempty"`
	RemoteFacts        *RemoteFacts `json:",omitempty"`
}

// RemoteFacts contains allowlisted observations from a remote task result.
// Missing numeric values remain absent, including when other counters are known.
type RemoteFacts struct {
	TotalTokens          *int64                      `json:"total_tokens,omitempty"`
	CostUSDMicros        *int64                      `json:"cost_usd_micros,omitempty"`
	Evidence             *map[string]json.RawMessage `json:"evidence,omitempty"`
	TraceID              string                      `json:"trace_id,omitempty"`
	Records              *RecordEvidence             `json:"records,omitempty"`
	QueueWaitMS          *int64                      `json:"queue_wait_ms,omitempty"`
	ExecutionMS          *int64                      `json:"execution_ms,omitempty"`
	ModelCalls           *int64                      `json:"real_model_calls,omitempty"`
	MCPCalls             *int64                      `json:"mcp_calls,omitempty"`
	WorkerExitConfirmed  *bool                       `json:"worker_exit_confirmed,omitempty"`
	RemoteExecutionState string                      `json:"remote_execution_state,omitempty"`
}

// PreflightObservation is an Infra decision, never a deployment permit.
type PreflightObservation struct {
	PlanDigest   string `json:"plan_digest,omitempty"`
	ID           string `json:"id"`
	Decision     string `json:"decision"`
	ExpiresEpoch int64  `json:"expires_epoch,omitempty"`
}

// MountObservation retains only the independent mount probe facts.
// A snapshot alone never grants permission to release the target.
type MountObservation struct {
	CheckedAt time.Time `json:"checked_at"`
	Status    string    `json:"status"`
	Health    string    `json:"health"`
	RootLVM   bool      `json:"root_lvm"`
	RootUUID  string    `json:"root_uuid,omitempty"`
}
