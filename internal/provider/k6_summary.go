package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

// K6Summary is endpoint-specific terminal evidence. A missing counter remains
// unknown. No terminal aggregate can establish a live coverage interval.
type K6Summary struct {
	OperationID     string   `json:"operation_id"`
	Iterations      int64    `json:"iterations"`
	Starts          *int64   `json:"starts,omitempty"`
	Dropped         *int64   `json:"dropped_iterations,omitempty"`
	P95MS           *float64 `json:"p95_ms,omitempty"`
	IncludeTimeouts *bool    `json:"include_timeouts"`
}

// K6Collector publishes only the contract's projection, excluding other requests,
// project-specific metric names and raw responses.
type K6Collector struct {
	Executor  ProcessOutputReader
	Artifacts ArtifactPublisher
}

// Collect reads the original process workspace after confirmed reclamation.
func (c K6Collector) Collect(ctx context.Context, op contract.OperationIntent, ref executor.ProcessRef) (artifact.Record, K6Summary, error) {
	var summary K6Summary
	if c.Executor == nil || c.Artifacts == nil || ref.Handle == "" || ref.RunID != op.RunID || ref.AttemptID != op.AttemptID || ref.OperationID != op.OperationID {
		return artifact.Record{}, summary, errors.New("wrong k6 summary binding")
	}
	i, _, err := capability.DecodeLoadStart(op)
	if err != nil {
		return artifact.Record{}, summary, err
	}
	reader, err := c.Executor.OpenOutput(ctx, ref, "summary.json")
	if err != nil {
		return artifact.Record{}, summary, err
	}
	summary, readErr := decodeK6Summary(reader, op.OperationID, i.Controls.IncludeTimeouts)
	if err = errors.Join(readErr, reader.Close()); err != nil {
		return artifact.Record{}, K6Summary{}, err
	}
	body, err := json.Marshal(summary)
	if err != nil {
		return artifact.Record{}, K6Summary{}, err
	}
	spec := artifact.PublicationSpec{
		Identity: artifact.PublicationIdentity{AttemptID: op.AttemptID, OutputSlot: "summary"},
		Kind:     contract.Ref{ID: "load-summary", Version: "v1"}, OriginalName: "summary.json",
	}
	record, err := c.Artifacts.Publish(ctx, spec, bytes.NewReader(body), summaryLimit)
	if err == nil && (record.Identity != spec.Identity || record.Kind != spec.Kind) {
		return artifact.Record{}, K6Summary{}, artifact.ErrIntegrity
	}
	return record, summary, err
}

const summaryLimit = 4096

// ReadK6Summary checks a preserved summary against the original start, using
// exactly the same contract as the first collection. The caller owns reader.
func ReadK6Summary(reader io.Reader, op contract.OperationIntent) (K6Summary, error) {
	i, _, err := capability.DecodeLoadStart(op)
	if err != nil {
		return K6Summary{}, err
	}
	return decodeK6Summary(reader, op.OperationID, i.Controls.IncludeTimeouts)
}

func decodeK6Summary(reader io.Reader, operation string, includeTimeouts bool) (K6Summary, error) {
	var summary K6Summary
	raw, err := io.ReadAll(io.LimitReader(reader, summaryLimit+1))
	if err != nil {
		return K6Summary{}, err
	}
	// Apply the stream's key checks before struct decoding can merge
	// duplicate or case-insensitive aliases into a valid-looking proof.
	if len(raw) > summaryLimit ||
		k6Fields(raw, "operation_id", "iterations", "starts", "dropped_iterations", "p95_ms", "include_timeouts") == nil ||
		json.Unmarshal(raw, &summary) != nil || summary.OperationID != operation ||
		summary.Iterations < 1 || summary.IncludeTimeouts == nil || *summary.IncludeTimeouts != includeTimeouts ||
		summary.Starts != nil && *summary.Starts < 0 || summary.Dropped != nil && *summary.Dropped < 0 ||
		summary.P95MS != nil && (*summary.P95MS < 0 || summary.Starts == nil || *summary.Starts == 0) {
		return K6Summary{}, errors.New("invalid k6 endpoint summary")
	}
	return summary, nil
}
