package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

// RequestCounter only translates the independent counter protocol. The
// response must supply its own attribution, including the observed operation.
type RequestCounter struct{ HTTP *executor.BoundHTTP }

func (r RequestCounter) ReadWindow(ctx context.Context, c contract.CollectCall) (contract.Observation, error) {
	var o contract.Observation
	q := url.Values{"scope": {c.Binding.Scope}, "run_id": {c.Run}, "step_key": {c.Step}, "attempt_id": {c.Attempt}, "observed_operation_id": {c.Original}, "window_start": {c.Start.UTC().Format(time.RFC3339Nano)}, "window_end": {c.End.UTC().Format(time.RFC3339Nano)}}
	raw, err := r.HTTP.CollectWindow(ctx, c.Deadline, q)
	if err != nil {
		return o, err
	}
	fields := UniqueObjectFields(raw.Body)
	if raw.Status != 200 || len(fields) != 10 {
		return o, errors.New("invalid counter response")
	}
	for _, key := range []string{"source_id", "source_version", "scope", "run_id", "step_key", "attempt_id", "observed_operation_id", "window_start", "window_end", "request_count"} {
		if fields[key] == nil {
			return o, errors.New("incomplete observation")
		}
	}
	if err = json.Unmarshal(raw.Body, &o); err != nil {
		return contract.Observation{}, err
	}
	return o, nil
}
