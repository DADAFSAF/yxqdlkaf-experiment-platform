package config

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// PreviewSettings maps deployment-owned project targets and a released tool
// contract to a local execution position.
type PreviewSettings struct {
	MaxActiveSteps      *uint16             `json:"max_active_steps,omitempty"`
	HTTPTasks           []HTTPTask          `json:"http_tasks,omitempty"`
	MiddlewareExecution bool                `json:"middleware_execution,omitempty"`
	Middleware          []MiddlewareRoute   `json:"middleware_routes,omitempty"`
	Comparison          *ComparisonSettings `json:"comparison,omitempty"`
	LatencyTargets      []LatencyTarget     `json:"latency_targets,omitempty"`
	Load                *LoadSettings       `json:"load,omitempty"`
	ProcessSlots        ExecutorSlots       `json:"process_slots,omitempty"`
	Location            Registration        `json:"execution_location"`
	Targets             []HTTPTarget        `json:"http_targets"`
	RecordingToolSHA256 string              `json:"recording_tool_sha256"`
	RecordingMaxBytes   int64               `json:"recording_max_bytes,omitempty"`
	Harness             *HarnessSettings    `json:"harness,omitempty"`
}

// MiddlewareRoute pins one pair of Infra operations to a registered target.
type MiddlewareRoute struct {
	PreflightMS    int64           `json:"preflight_ms"`
	DeploymentMS   int64           `json:"deployment_ms"`
	ProjectID      string          `json:"project_id"`
	Service        contract.Ref    `json:"service"`
	Origin         string          `json:"origin"`
	Target         contract.Ref    `json:"target"`
	PreflightStep  string          `json:"preflight_step"`
	DeploymentStep string          `json:"deployment_step"`
	Instances      json.RawMessage `json:"instances"`
}

// Registration identifies an exact deployed instance.
type Registration struct {
	Authority string `json:"authority"`
	ID        string `json:"id"`
	Revision  string `json:"revision"`
}

// ComparisonSettings pins the interpreter and project workspaces for preview.
type ComparisonSettings struct {
	Execution  *ComparisonExecutionSettings `json:"execution,omitempty"`
	ToolSHA256 string                       `json:"tool_sha256"`
	Targets    []ComparisonTarget           `json:"targets"`
}

// ComparisonExecutionSettings points to an installed, deployment-owned toolchain.
type ComparisonExecutionSettings struct {
	Libraries          *python.EnvironmentCache `json:"-"`
	Unavailable        bool                     `json:"-"`
	DisabledGenerators map[string]bool          `json:"-"`
	EnvironmentSHA256  string                   `json:"-"`
	Generators         map[string]string        `json:"generators,omitempty"`
	Python             string                   `json:"python"`
	PythonHome         string                   `json:"python_home"`
	PackageDirectory   string                   `json:"package_directory"`
	Workspace          string                   `json:"workspace"`
	CgroupRoot         string                   `json:"cgroup_root"`
}

// ComparisonTarget registers a comparison workspace and its optional generator.
type ComparisonTarget struct {
	GeneratorSHA256 string `json:"generator_sha256,omitempty"`
	Registration
	ProjectID string `json:"project_id"`
}

// HTTPTarget is an operator-maintained, project-scoped recording target.
type HTTPTarget struct {
	RecordingReadiness string `json:"recording_readiness,omitempty"`
	Registration
	ProjectID string `json:"project_id"`
	URL       string `json:"url"`
}

// ReadPreviewSettings reads one deployed declaration. An empty path means that
// deployed execution bindings have not been configured.
func ReadPreviewSettings(path string) (*PreviewSettings, error) {
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	const maximumBytes = 1024 * 1024
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maximumBytes {
		return nil, errors.New("preview deployment declaration must be a regular file within 1 MiB")
	}
	limited := &io.LimitedReader{R: file, N: maximumBytes + 1}
	return decodePreview(limited)
}

func decodePreview(limited *io.LimitedReader) (*PreviewSettings, error) {
	var err error
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	var value PreviewSettings
	if err := decoder.Decode(&value); err != nil {
		return nil, errors.New("invalid preview deployment declaration")
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) || limited.N == 0 {
		return nil, errors.New("preview deployment declaration requires one JSON object within 1 MiB")
	}
	if n := value.MaxActiveSteps; n != nil && !validStepLimit(*n) {
		return nil, errors.New("max_active_steps must be between 2 and 8")
	}
	if _, _, _, err := value.ProcessSlots.Limits(); err != nil {
		return nil, err
	}
	if value.Harness != nil {
		if _, _, _, err := value.Harness.HTTPSlots.Limits(); err != nil {
			return nil, err
		}
	}
	if value.Comparison != nil && value.Comparison.Execution != nil {
		cfg := value.Comparison.Execution
		cfg.Libraries = new(python.EnvironmentCache)
		cfg.EnvironmentSHA256, err = cfg.Libraries.Digest(context.Background(), cfg.PythonHome, cfg.PackageDirectory)
		cfg.Unavailable = err != nil
	}
	return &value, nil
}

// Sustained pairs need two workers regardless of executor capacity.
func validStepLimit(n uint16) bool { return n >= 2 && n <= 8 }
