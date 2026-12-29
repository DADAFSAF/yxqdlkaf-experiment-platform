package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

// K6Assets is a deployment-owned executable and a resolved immutable project
// script and dataset. The Executor verifies the executable while staging it.
type K6Assets struct {
	Executable, Version string
	MaxExecutableBytes  int64
	MaxLogBytes         int
	Script              []byte
	Artifacts           *artifact.Lifecycle
	Uses                artifact.BoundUseReader
	MaxSampleBytes      int64
}

// K6Strategy is scoped to one original start. Never share its pipe across runs.
type K6Strategy struct {
	identity contract.StartIdentity
	spec     executor.ProcessSpec
	used     atomic.Bool
}

func k6Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// NewK6Strategy verifies resolved content before constructing the process spec.
func NewK6Strategy(op contract.OperationIntent, assets K6Assets) (*K6Strategy, *LoadStream, error) {
	i, origin, err := capability.DecodeLoadStart(op)
	if err != nil {
		return nil, nil, err
	}
	var b struct {
		Tool   string `json:"tool_artifact_sha256"`
		Script string `json:"support_artifact_sha256"`
		Digest string `json:"contract_digest"`
	}
	if contract.ParseHTTPEndpoint(i.Endpoint) == nil || op.Provider != (contract.Ref{ID: capability.K6Implementation, Version: "v1"}) ||
		op.Executor != (contract.Ref{ID: capability.NativeExecutor, Version: "v1"}) ||
		json.Unmarshal(op.Binding, &b) != nil || op.BindingDigest == "" || b.Digest != op.BindingDigest || len(b.Tool) != 64 ||
		op.RecordedAt.IsZero() || !op.Deadline.After(op.RecordedAt) ||
		!filepath.IsAbs(assets.Executable) || assets.Version != i.ToolVersion || assets.MaxExecutableBytes <= 0 || assets.MaxLogBytes <= 0 ||
		len(assets.Script) == 0 || k6Digest(assets.Script) != b.Script || !i.Sample.Valid() || len(i.SampleSHA256) != 64 ||
		assets.Artifacts == nil || assets.Uses == nil || assets.MaxSampleBytes <= 0 {
		return nil, nil, errors.New("invalid k6 release or changed project inputs")
	}
	use := artifact.BoundUse{RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, OperationID: op.OperationID,
		Slot: "sample", Ref: i.Sample, Kind: contract.Ref{ID: "load-dataset", Version: "v1"}}
	ledger := loadSampleReader{assets.Uses, i.SampleSHA256, assets.MaxSampleBytes}
	c := i.Controls
	stream := newLoadStream(origin, op.RecordedAt, time.Duration(c.WindowMS)*time.Millisecond)
	spec := executor.ProcessSpec{
		ExpectedVersion: i.ToolVersion, Executable: assets.Executable, SHA256: b.Tool, MaxExecutableBytes: assets.MaxExecutableBytes, MaxLogBytes: assets.MaxLogBytes,
		Arguments: []string{"run", "--quiet", "--no-usage-report", "--log-format=json", "--address", "", "--out", "json", "entry.js"},
		Environment: []string{"HOME=.", "TMPDIR=.", "K6_AUTO_EXTENSION_RESOLUTION=false", "PG_RATE=" + strconv.FormatInt(c.IterationsPerSecond, 10),
			"PG_DURATION=" + strconv.FormatInt(c.DurationSeconds, 10) + "s", "PG_VUS=" + strconv.FormatInt(c.MaxVUs, 10),
			"PG_INCLUDE_TIMEOUTS=" + strconv.FormatBool(c.IncludeTimeouts), "PG_OPERATION=" + op.OperationID, "PG_METHOD=" + i.Method, "PG_ENDPOINT=" + i.Endpoint},
		SupportFiles: map[string][]byte{"entry.js": []byte(k6Entry), "workload.js": append([]byte(nil), assets.Script...)},
		InputFiles: []executor.InputFile{{Name: "sample.dat", MaxBytes: assets.MaxSampleBytes,
			Open: func(ctx context.Context) (io.ReadCloser, error) { return assets.Artifacts.OpenBound(ctx, ledger, use) }}},
		OutputFiles: []string{"summary.json"}, Metrics: k6Pipe{stream},
	}
	if i.DatasetStep != "" {
		spec.InputFiles = append(spec.InputFiles, scriptDataset(op, i.DatasetStep, assets.Artifacts, assets.Uses))
		spec.Environment = append(spec.Environment, "PG_HAS_DATASET=1")
	}
	spec, err = specWithProjectFiles(spec, op, assets.Artifacts, assets.Uses, i.Script, i.Template, "workload.js", assets.Script, i.MatchesTemplate)
	if err != nil {
		return nil, nil, err
	}
	return &K6Strategy{identity: (contract.StartCall{Intent: op}).Identity(), spec: spec}, stream, nil
}

type loadSampleReader struct {
	artifact.BoundUseReader
	digest  string
	maximum int64
}

func (r loadSampleReader) FindBoundUse(ctx context.Context, use artifact.BoundUse) (artifact.LifecycleRecord, error) {
	rec, err := r.BoundUseReader.FindBoundUse(ctx, use)
	if err != nil {
		return artifact.LifecycleRecord{}, err
	}
	if rec.Body.SHA256 != r.digest || rec.Body.SizeBytes < 1 || rec.Body.SizeBytes > r.maximum {
		return artifact.LifecycleRecord{}, errors.New("registered load sample differs from frozen content or exceeds limit")
	}
	return rec, nil
}

// Prepare never runs the script or opens a connection.
func (s *K6Strategy) Prepare(ctx context.Context, op contract.OperationIntent) (executor.ProcessSpec, error) {
	if err := ctx.Err(); err != nil {
		return executor.ProcessSpec{}, err
	}
	if op.Action != contract.ActionStart || (contract.StartCall{Intent: op}).Identity() != s.identity || !s.used.CompareAndSwap(false, true) {
		return executor.ProcessSpec{}, errors.New("changed or reused k6 start")
	}
	return s.spec, nil
}

// Project code can perform setup and verification requests separately. Only
// calls through send target the pinned endpoint and increment its start count.
const k6Entry = `import http from 'k6/http';
import { Counter, Trend } from 'k6/metrics';
import exercise from './workload.js';
const ticks = new Counter('pg_tick');
const starts = new Counter('pg_request_starts');
const ok = new Counter('pg_http_ok');
const failed = new Counter('pg_http_failed');
const latency = new Trend('pg_elapsed_ms', true);
const includeTimeouts = __ENV.PG_INCLUDE_TIMEOUTS === 'true';
const sample = open('./sample.dat');
const dataset = __ENV.PG_HAS_DATASET === '1' ? open('./input.jsonl') : undefined;
const method = __ENV.PG_METHOD;
const endpoint = __ENV.PG_ENDPOINT;
export const options = {
 tags: { pg_operation: __ENV.PG_OPERATION },
 scenarios: { pg_load: { executor: 'constant-arrival-rate',
 rate: Number(__ENV.PG_RATE), timeUnit: '1s', duration: __ENV.PG_DURATION,
 preAllocatedVUs: Number(__ENV.PG_VUS), maxVUs: Number(__ENV.PG_VUS), gracefulStop: '0s' } }
};
function send(body, params) {
 starts.add(1);
 const start = Date.now();
 const response = http.request(method, endpoint, body, params);
 if (response.status >= 200 && response.status < 400) ok.add(1); else failed.add(1);
 const timedOut = response.error_code === 1050 || response.error_code === 1211;
 if (response.status > 0 || (includeTimeouts && timedOut)) latency.add(Date.now() - start);
 return response;
}
export default function () {
 ticks.add(1);
 if (dataset === undefined) exercise(sample, send);
 else exercise(sample, send, dataset);
}
export function handleSummary(data) {
 const metrics = data.metrics;
 const count = name => metrics[name] && metrics[name].values.count;
 const summary = {
  operation_id: __ENV.PG_OPERATION, iterations: count('pg_tick'),
  starts: count('pg_request_starts'), dropped_iterations: count('dropped_iterations'),
  include_timeouts: includeTimeouts,
  p95_ms: metrics.pg_elapsed_ms && metrics.pg_elapsed_ms.values['p(95)']
 };
 return {'outputs/summary.json': JSON.stringify(summary)};
}
`

// K6Process shares the native control channel but never a start's metric pipe.
type K6Process struct {
	*Process
	assets K6Assets
}

// NewK6Process binds the deployment assets once, before admission opens.
func NewK6Process(native ProcessExecutor, assets K6Assets) (*K6Process, error) {
	process, err := NewProcess(native, nil)
	if err != nil {
		return nil, err
	}
	return &K6Process{Process: process, assets: assets}, nil
}

type k6Start struct {
	assets K6Assets
	stream *LoadStream
}

func (s *k6Start) Prepare(ctx context.Context, op contract.OperationIntent) (executor.ProcessSpec, error) {
	strategy, stream, err := NewK6Strategy(op, s.assets)
	if err != nil {
		return executor.ProcessSpec{}, err
	}
	s.stream = stream
	return strategy.Prepare(ctx, op)
}

// Start hands the stream back with the original handle, without a global registry.
func (p *K6Process) Start(ctx context.Context, call contract.StartCall) (contract.StartReceipt, error) {
	strategy := &k6Start{assets: p.assets}
	process := Process{executor: p.executor, strategy: strategy}
	receipt, err := process.Start(ctx, call)
	if receipt.Delivery == contract.Dispatched && strategy.stream != nil {
		receipt.Load = strategy.stream
	}
	return receipt, err
}

// Control qualifies the original process result only after verified reclamation.
// Exit 107 alone indicates a script exception, not necessarily a missing module.
func (p *K6Process) Control(ctx context.Context, call contract.ControlCall) (contract.ControlReceipt, error) {
	receipt, err := p.Process.Control(ctx, call)
	s := receipt.Snapshot
	if err != nil || s == nil || !s.Exited || !s.Reclaimed || s.ToolFailure != "" || s.ExitCode == nil || *s.ExitCode != 107 {
		return receipt, err
	}
	s.ToolFailure = contract.ScriptException
	if logs, ok := p.executor.(interface {
		RawLogs(executor.ProcessRef) ([]byte, []byte, bool, error)
	}); ok {
		ref := executor.ProcessRef{RunID: call.RunID, AttemptID: call.AttemptID, OperationID: call.OperationID, Handle: call.Handle}
		combined, stderr, cut, logErr := logs.RawLogs(ref)
		if logErr == nil && !cut && (missingK6Module(stderr) || missingK6Module(combined)) {
			s.ToolFailure = contract.MissingDependency
		}
	}
	return receipt, nil
}

func missingK6Module(stderr []byte) bool {
	for line := range bytes.Lines(stderr) {
		var event struct{ Level, Hint, Msg string }
		if json.Unmarshal(line, &event) != nil || event.Level != "error" || event.Hint != "script exception" {
			continue
		}
		if strings.HasPrefix(event.Msg, "GoError: unknown module: k6/") {
			return true
		}
	}
	return false
}
