package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python/mitmdump"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

const replayOutput = "replay.json"

// ErrInvalidReplayResult indicates that the stopped process produced an invalid result.
var ErrInvalidReplayResult = errors.New("invalid replay result for original sample")

// ReplayStrategy prepares serial client replay with the original bound input.
type ReplayStrategy struct {
	Executable         string
	MaxExecutableBytes int64
	MaxLogBytes        int
	Artifacts          *artifact.Lifecycle
	Uses               artifact.BoundUseReader
}

// Prepare translates the committed replay contract without sending requests.
func (s ReplayStrategy) Prepare(ctx context.Context, op contract.OperationIntent) (executor.ProcessSpec, error) {
	if err := ctx.Err(); err != nil {
		return executor.ProcessSpec{}, err
	}
	if s.Artifacts == nil || s.Uses == nil {
		return executor.ProcessSpec{}, errors.New("replay requires confirmed artifact input storage")
	}
	intent, err := decodeReplay(op)
	if err != nil {
		return executor.ProcessSpec{}, err
	}
	var bound struct {
		Tool  string `json:"tool_artifact_sha256"`
		Addon string `json:"support_artifact_sha256"`
	}
	if err := json.Unmarshal(op.Binding, &bound); err != nil {
		return executor.ProcessSpec{}, err
	}
	addon, digest, err := mitmdump.Replay()
	if err != nil {
		return executor.ProcessSpec{}, err
	}
	if bound.Tool == "" || bound.Addon != digest {
		return executor.ProcessSpec{}, errors.New("replay artifacts differ from frozen binding")
	}
	use := artifact.BoundUse{RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID,
		OperationID: op.OperationID, Slot: "sample", Ref: *intent.Sample, Kind: contract.Ref{ID: "http-capture", Version: "v1"}}
	return executor.ProcessSpec{
		Executable: s.Executable, SHA256: bound.Tool, MaxExecutableBytes: s.MaxExecutableBytes, MaxLogBytes: s.MaxLogBytes,
		Environment: []string{"PYTHONDONTWRITEBYTECODE=1", "TMPDIR=."},
		Arguments: []string{"-n", "-s", "replay.py", "--set", "confdir=mitmproxy-config", "--set", "flow_detail=0",
			"--set", "client_replay_concurrency=1", "--set", "stream_large_bodies=1",
			"--set", "pg_replay_endpoint=" + intent.Endpoint, "--set", "pg_replay_max_entries=" + strconv.Itoa(intent.MaxEntries),
			"--set", "pg_replay_timeout=" + strconv.Itoa(intent.TimeoutSeconds)},
		SupportFiles: map[string][]byte{"replay.py": addon},
		InputFiles: []executor.InputFile{{Name: "sample.flow", MaxBytes: intent.MaxSampleBytes,
			Open: func(ctx context.Context) (io.ReadCloser, error) { return s.Artifacts.OpenBound(ctx, s.Uses, use) }}},
		OutputFiles: []string{replayOutput},
	}, nil
}

func decodeReplay(op contract.OperationIntent) (capability.HTTPReplayIntent, error) {
	var intent capability.HTTPReplayIntent
	if !json.Valid(op.Payload) {
		return intent, errors.New("invalid frozen replay intent")
	}
	decoder := json.NewDecoder(bytes.NewReader(op.Payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&intent); err != nil {
		return intent, fmt.Errorf("decode frozen replay intent: %w", err)
	}
	if contract.ParseHTTPEndpoint(intent.Endpoint) == nil || intent.Sample == nil || !intent.Sample.Valid() ||
		intent.MaxEntries <= 0 || intent.MaxEntries > 1000 || intent.TimeoutSeconds <= 0 || intent.TimeoutSeconds > 30 ||
		intent.MaxSampleBytes <= 0 || intent.MaxSampleBytes > capability.HTTPRecordMaxBytes {
		return intent, errors.New("invalid frozen replay target, input or limits")
	}
	return intent, nil
}

// ReplayEntry reports response evidence or an explicitly known delivery gap.
type ReplayEntry struct {
	Position       int    `json:"position"`
	ExpectedStatus int    `json:"expected_status"`
	State          string `json:"state"`
	Status         int    `json:"status,omitempty"`
}

// ReplaySummary describes per-position facts without retaining HTTP bodies.
type ReplaySummary struct {
	Reason  string        `json:"reason"`
	Entries []ReplayEntry `json:"entries"`
}

// ReplayCollector verifies and publishes a replay result for its original output slot.
type ReplayCollector struct {
	Executor  ProcessOutputReader
	Artifacts ArtifactPublisher
}

// Collect validates a completed output before recording the artifact.
func (c ReplayCollector) Collect(ctx context.Context, op contract.OperationIntent, ref executor.ProcessRef) (artifact.Record, ReplaySummary, error) {
	if c.Executor == nil || c.Artifacts == nil || ref.Handle == "" ||
		op.RunID == "" || op.AttemptID == "" || op.OperationID == "" ||
		ref.RunID != op.RunID || ref.AttemptID != op.AttemptID || ref.OperationID != op.OperationID {
		return artifact.Record{}, ReplaySummary{}, errors.New("replay collection requires original operation and output channel")
	}
	intent, err := decodeReplay(op)
	if err != nil {
		return artifact.Record{}, ReplaySummary{}, err
	}
	reader, err := c.Executor.OpenOutput(ctx, ref, replayOutput)
	if errors.Is(err, fs.ErrNotExist) {
		return artifact.Record{}, ReplaySummary{}, ErrInvalidReplayResult
	}
	if err != nil {
		return artifact.Record{}, ReplaySummary{}, err
	}
	defer reader.Close()
	const maximum int64 = 256 * 1024
	body, err := io.ReadAll(io.LimitReader(reader, maximum+1))
	if err != nil {
		return artifact.Record{}, ReplaySummary{}, err
	}
	if len(body) > int(maximum) {
		return artifact.Record{}, ReplaySummary{}, ErrInvalidReplayResult
	}
	summary, ok := decodeReplaySummary(body, intent.MaxEntries)
	if !ok {
		return artifact.Record{}, ReplaySummary{}, ErrInvalidReplayResult
	}
	record, err := c.Artifacts.Publish(ctx, artifact.PublicationSpec{
		Identity: artifact.PublicationIdentity{AttemptID: op.AttemptID, OutputSlot: "result"},
		Kind:     contract.Ref{ID: "http-replay-result", Version: "v1"}, OriginalName: replayOutput,
	}, bytes.NewReader(body), maximum)
	if err != nil {
		return artifact.Record{}, ReplaySummary{}, err
	}
	return record, summary, nil
}

// Decode exact wire keys before publication. A duplicate status or position
// must never overwrite a different delivery outcome in the same record.
func decodeReplaySummary(body []byte, maximum int) (ReplaySummary, bool) {
	fields := UniqueObjectFields(body)
	var rows []json.RawMessage
	if len(fields) != 2 || json.Unmarshal(fields["entries"], &rows) != nil || rows == nil || len(rows) > maximum {
		return ReplaySummary{}, false
	}
	s := ReplaySummary{Reason: FieldText(fields["reason"]), Entries: make([]ReplayEntry, len(rows))}
	for i, row := range rows {
		f := UniqueObjectFields(row)
		e := &s.Entries[i]
		e.State = FieldText(f["state"])
		if json.Unmarshal(f["position"], &e.Position) != nil || json.Unmarshal(f["expected_status"], &e.ExpectedStatus) != nil {
			return ReplaySummary{}, false
		}
		if e.State == "responded" {
			if len(f) != 4 || json.Unmarshal(f["status"], &e.Status) != nil {
				return ReplaySummary{}, false
			}
		} else if len(f) != 3 {
			return ReplaySummary{}, false
		}
	}
	return s, s.valid(maximum)
}

func (s ReplaySummary) valid(maximum int) bool {
	if len(s.Entries) == 0 {
		return s.Reason == "invalid_sample"
	}
	if len(s.Entries) > maximum {
		return false
	}
	unknown := false
	for i, entry := range s.Entries {
		if entry.Position != i+1 || !validStatus(entry.ExpectedStatus) {
			return false
		}
		switch entry.State {
		case "responded":
			if unknown || !validStatus(entry.Status) {
				return false
			}
		case "unknown":
			if unknown || entry.Status != 0 {
				return false
			}
			unknown = true
		case "not_sent":
			if !unknown || entry.Status != 0 {
				return false
			}
		default:
			return false
		}
	}
	return unknown && s.Reason == "request_outcome_unknown" || !unknown && s.Reason == "finished"
}

func validStatus(code int) bool { return code >= 200 && code <= 599 }
