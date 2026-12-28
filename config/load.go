package config

import "github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"

// LoadSettings pins the local tool and the approved project targets.
// Location in PreviewSettings identifies the machine generating traffic.
type LoadSettings struct {
	Execution   *LoadExecutionSettings `json:"execution,omitempty"`
	ToolVersion string                 `json:"tool_version"`
	ToolSHA256  string                 `json:"tool_sha256"`
	Targets     []LoadTarget           `json:"targets"`
}

// LoadExecutionSettings opts a Linux deployment into native execution.
// Scripts maps registered SHA-256 digests to deployment-owned files.
type LoadExecutionSettings struct {
	Unavailable     bool                     `json:"-"`
	DisabledScripts map[string]bool          `json:"-"`
	Workload        *contract.WorkloadTarget `json:"workload,omitempty"`
	Executable      string                   `json:"executable"`
	Workspace       string                   `json:"workspace"`
	CgroupRoot      string                   `json:"cgroup_root"`
	Scripts         map[string]string        `json:"scripts"`
}

// LoadAsset references an immutable project-owned template or dataset.
type LoadAsset struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

// ObservationReader is an optional independently registered request counter.
type ObservationReader struct {
	Source   contract.Ref `json:"source"`
	Origin   string       `json:"origin"`
	Scope    string       `json:"scope"`
	BudgetMS int64        `json:"budget_ms"`
}

// LoadTarget separates the HTTP service identity from its hosting machine.
// Both machines use the same Infra identity namespace.
type LoadTarget struct {
	Reader        *ObservationReader `json:"observation_reader,omitempty"`
	ResetApproval *ResetApproval     `json:"reset_approval,omitempty"`
	Registration
	ProjectID              string       `json:"project_id"`
	Machine                Registration `json:"machine"`
	ResetScope             Registration `json:"reset_scope"`
	ObservationSource      Registration `json:"observation_source"`
	Method                 string       `json:"method"`
	URL                    string       `json:"url"`
	Script                 LoadAsset    `json:"script"`
	Sample                 LoadAsset    `json:"sample"`
	MaxIterationsPerSecond int64        `json:"max_iterations_per_second"`
	MaxVUs                 int64        `json:"max_vus"`
	MaxDurationSeconds     int64        `json:"max_duration_seconds"`
}

// LatencyTarget pins a single response path and its allowed source of traffic.
// No client-supplied URL, proxy name or rule name is accepted.
type LatencyTarget struct {
	Control *ProxyControl `json:"control,omitempty"`
	Registration
	ProjectID          string       `json:"project_id"`
	LoadTarget         Registration `json:"load_target"`
	ResetScope         Registration `json:"reset_scope"`
	ObservationSource  Registration `json:"observation_source"`
	Instance           Registration `json:"instance"`
	ProxyName          string       `json:"proxy_name"`
	Direction          string       `json:"direction"`
	ToolVersion        string       `json:"tool_version"`
	MaxLatencyMS       int64        `json:"max_latency_ms"`
	MaxDurationSeconds int64        `json:"max_duration_seconds"`
	ControlBudgetMS    int64        `json:"control_budget_ms"`
}

// ProxyControl pins a private management origin and the expected data route.
type ProxyControl struct {
	BaseURL  string `json:"base_url"`
	Listen   string `json:"listen"`
	Upstream string `json:"upstream"`
}

// ResetApproval is an operator-maintained reference to the approval for
// this project target. Its presence alone never enables execution.
type ResetApproval struct {
	ExpectedMount *contract.ResetBaseline `json:"expected_mount,omitempty"`
	Route         *contract.ResetRoute    `json:"route,omitempty"`
	Registration
	BindingSHA256    string       `json:"binding_sha256"`
	Volume           string       `json:"volume"`
	ExclusiveLease   Registration `json:"exclusive_lease"`
	StorageClearance Registration `json:"storage_clearance"`
	Baseline         Registration `json:"baseline"`
	ResetBudgetMS    int64        `json:"reset_budget_ms"`
	CheckBudgetMS    int64        `json:"check_budget_ms"`
}
