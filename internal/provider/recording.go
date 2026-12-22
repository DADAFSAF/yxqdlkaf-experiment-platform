package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"net/url"
	"strconv"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python/mitmdump"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

// ErrNoCompleteCapture means normal completion yielded no entire flow.
var ErrNoCompleteCapture = errors.New("recording contains no complete flow")

// ErrInvalidCaptureOutput means the stopped recorder produced invalid or missing output.
var ErrInvalidCaptureOutput = errors.New("invalid or missing recorder output")

const (
	captureFile   = "capture.flow"
	captureStatus = "capture-status.json"
)

// RecordingStrategy maps the frozen HTTP capture contract to a deployed mitmdump.
// The listener must be loopback. Executable is a registered standalone distribution.
type RecordingStrategy struct {
	Executable         string
	ListenAddress      netip.AddrPort
	MaxExecutableBytes int64
	MaxLogBytes        int
}

// Prepare builds verified native launch inputs without starting mitmdump.
func (s RecordingStrategy) Prepare(ctx context.Context, operation contract.OperationIntent) (executor.ProcessSpec, error) {
	if err := ctx.Err(); err != nil {
		return executor.ProcessSpec{}, err
	}
	if !s.ListenAddress.Addr().IsLoopback() || s.ListenAddress.Port() == 0 {
		return executor.ProcessSpec{}, errors.New("recording requires a configured loopback listener and nonzero port")
	}
	intent, endpoint, err := decodeRecording(operation)
	if err != nil {
		return executor.ProcessSpec{}, err
	}
	var binding struct {
		Readiness string `json:"readiness"`
		Tool      string `json:"tool_artifact_sha256"`
		Addon     string `json:"support_artifact_sha256"`
	}
	if err := json.Unmarshal(operation.Binding, &binding); err != nil {
		return executor.ProcessSpec{}, fmt.Errorf("decode frozen recording tool binding: %w", err)
	}
	addon, digest, err := mitmdump.Recorder()
	if err != nil {
		return executor.ProcessSpec{}, err
	}
	if binding.Tool == "" || binding.Addon != digest {
		return executor.ProcessSpec{}, errors.New("deployed recording artifacts differ from the frozen binding")
	}
	var readinessOutput, stopFile string
	environment := []string{"PYTHONDONTWRITEBYTECODE=1", "TMPDIR=."}
	if binding.Readiness == contract.CaptureOpenV1 {
		readinessOutput = captureFile
		if operation.SlotGroup != nil && operation.SlotGroup.CooperativeStop && operation.SlotGroup.Leader == operation.StepKey {
			stopFile = "finish.request"
			environment = append(environment, "PG_CAPTURE_FINISH=1")
		}
	}
	const addonName = "record.py"
	return executor.ProcessSpec{
		ReadinessOutput: readinessOutput, Executable: s.Executable, SHA256: binding.Tool, MaxExecutableBytes: s.MaxExecutableBytes, MaxLogBytes: s.MaxLogBytes,
		Environment: environment, StopFile: stopFile,
		Arguments: []string{"--mode", "reverse:" + endpoint.Scheme + "://" + endpoint.Host, "--listen-host", s.ListenAddress.Addr().String(),
			"--listen-port", strconv.Itoa(int(s.ListenAddress.Port())), "-s", addonName, "--set", "confdir=mitmproxy-config",
			"--set", "connection_strategy=lazy", "--set", "http3=false", "--set", "websocket=false",
			"--set", "flow_detail=0", "--set", "pg_endpoint=" + intent.Endpoint,
			"--set", "pg_capture_seconds=" + strconv.FormatInt(intent.DurationSeconds, 10), "--set", "pg_capture_bytes=" + strconv.FormatInt(intent.MaxBytes, 10)},
		SupportFiles: map[string][]byte{addonName: addon}, OutputFiles: []string{captureFile, captureStatus},
	}, nil
}

func decodeRecording(operation contract.OperationIntent) (capability.HTTPRecordingIntent, *url.URL, error) {
	var intent capability.HTTPRecordingIntent
	decoder := json.NewDecoder(bytes.NewReader(operation.Payload))
	decoder.DisallowUnknownFields()
	if !json.Valid(operation.Payload) {
		return intent, nil, errors.New("invalid frozen recording intent")
	}
	if err := decoder.Decode(&intent); err != nil {
		return intent, nil, fmt.Errorf("decode frozen recording intent: %w", err)
	}
	endpoint, err := url.Parse(intent.Endpoint)
	if err != nil || endpoint.Hostname() == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
		endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || intent.DurationSeconds <= 0 || intent.DurationSeconds > 300 ||
		intent.MaxBytes <= 0 || intent.MaxBytes > capability.HTTPRecordMaxBytes {
		return intent, nil, errors.New("invalid frozen recording endpoint or limits")
	}
	return intent, endpoint, nil
}

// ProcessOutputReader exposes only declared native outputs from a reclaimed process.
type ProcessOutputReader interface {
	OpenOutput(context.Context, executor.ProcessRef, string) (io.ReadCloser, error)
}

// ArtifactPublisher saves the verified output body using the original producer identity.
type ArtifactPublisher interface {
	Publish(context.Context, artifact.PublicationSpec, io.Reader, int64) (artifact.Record, error)
}

// RecordingCollector maps a finalized native capture to the original capture slot.
type RecordingCollector struct {
	Executor  ProcessOutputReader
	Artifacts ArtifactPublisher
}

// CaptureResult contains the committed capture and its original stop reason.
type CaptureResult struct {
	Artifact   artifact.Record
	StopReason string
	FlowCount  int64
}

// Collect reads the exact completed output from the original attempt. It retains
// the workspace on uncertain publication so a later collection can reuse it.
func (c RecordingCollector) Collect(ctx context.Context, operation contract.OperationIntent, ref executor.ProcessRef) (CaptureResult, error) {
	return c.collect(ctx, operation, ref, false)
}

// CollectAfterStop requires a cooperative completion manifest matching a
// confirmed stop request. A natural limit cannot satisfy this condition.
func (c RecordingCollector) CollectAfterStop(ctx context.Context, operation contract.OperationIntent, ref executor.ProcessRef) (CaptureResult, error) {
	return c.collect(ctx, operation, ref, true)
}

func (c RecordingCollector) collect(ctx context.Context, operation contract.OperationIntent, ref executor.ProcessRef, planned bool) (CaptureResult, error) {
	if c.Executor == nil || c.Artifacts == nil || ref.Handle == "" ||
		ref.RunID != operation.RunID || ref.AttemptID != operation.AttemptID || ref.OperationID != operation.OperationID {
		return CaptureResult{}, errors.New("capture collection requires the original attempt and process output channel")
	}
	intent, _, err := decodeRecording(operation)
	if err != nil {
		return CaptureResult{}, err
	}
	status, err := c.readStatus(ctx, ref, intent.MaxBytes, planned)
	if err != nil {
		return CaptureResult{}, err
	}
	output, err := c.Executor.OpenOutput(ctx, ref, captureFile)
	if errors.Is(err, fs.ErrNotExist) {
		return CaptureResult{}, ErrInvalidCaptureOutput
	}
	if err != nil {
		return CaptureResult{}, err
	}
	defer output.Close()
	result, err := c.Artifacts.Publish(ctx, artifact.PublicationSpec{
		Identity: artifact.PublicationIdentity{AttemptID: operation.AttemptID, OutputSlot: "capture"},
		Kind:     contract.Ref{ID: "http-capture", Version: "v1"}, OriginalName: captureFile,
	}, &exactCapture{source: output, remaining: status.Size}, intent.MaxBytes)
	if err != nil {
		return CaptureResult{}, err
	}
	return CaptureResult{Artifact: result, StopReason: status.Reason, FlowCount: status.Count}, nil
}

type captureSummary struct {
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
	Size   int64  `json:"size_bytes"`
}

func (c RecordingCollector) readStatus(ctx context.Context, ref executor.ProcessRef, limit int64, planned bool) (captureSummary, error) {
	reader, err := c.Executor.OpenOutput(ctx, ref, captureStatus)
	if errors.Is(err, fs.ErrNotExist) {
		return captureSummary{}, ErrInvalidCaptureOutput
	}
	if err != nil {
		return captureSummary{}, err
	}
	defer reader.Close()
	raw, err := io.ReadAll(io.LimitReader(reader, 1025))
	if err != nil {
		return captureSummary{}, err
	}
	var result captureSummary
	if len(raw) > 1024 || json.Unmarshal(raw, &result) != nil ||
		(planned && result.Reason != "stop_after" || !planned && result.Reason != "duration_limit" && result.Reason != "size_limit") || result.Count < 0 || result.Size < 0 || result.Size > limit || (result.Count == 0) != (result.Size == 0) {
		return captureSummary{}, ErrInvalidCaptureOutput
	}
	if result.Count == 0 {
		return captureSummary{}, ErrNoCompleteCapture
	}
	return result, nil
}

type exactCapture struct {
	source    io.Reader
	remaining int64
}

func (r *exactCapture) Read(data []byte) (int, error) {
	n, err := r.source.Read(data)
	r.remaining -= int64(n)
	if r.remaining < 0 || (errors.Is(err, io.EOF) && r.remaining != 0) {
		return n, artifact.ErrIntegrity
	}
	return n, err
}
