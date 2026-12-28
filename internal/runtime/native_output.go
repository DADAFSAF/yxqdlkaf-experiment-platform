package runtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

// Collectors only receive a reclaimed original process. Unconfirmed outputs
// stay available for recovery. Load publication holds its own evidence lock.
type nativeOutput struct {
	intent  contract.OperationIntent
	ref     executor.ProcessRef
	result  *persistence.TrafficCompletion
	state   *trafficRunControl
	release func() error
}

func loadFailure(err error) string {
	if errors.Is(err, errLoadObservation) {
		return "load_observation_failed"
	}
	if errors.Is(err, errLoadLimit) {
		return "load_error_limit"
	}
	return "load_interrupted"
}

func (r *TrafficRuntime) publishLoad(ctx context.Context, o nativeOutput) error {
	return r.finishLoadSummary(ctx, o.intent, o.ref, o.result, o.release)
}

func (r *TrafficRuntime) publishComparison(ctx context.Context, o nativeOutput) error {
	if err := r.collectComparison(ctx, o.intent, o.ref, o.result); err != nil {
		return err
	}
	return o.release()
}

func (r *TrafficRuntime) publishReplay(ctx context.Context, o nativeOutput) error {
	if err := r.collectReplay(ctx, o.intent, o.ref, o.result); err != nil {
		return err
	}
	return o.release()
}

func (r *TrafficRuntime) publishDataset(cleanup context.Context, o nativeOutput) error {
	intent, ref, result := o.intent, o.ref, o.result
	record, coverage, err := r.GeneratorCollector.Collect(cleanup, intent, ref)
	if errors.Is(err, provider.ErrInvalidGeneratedDataset) {
		result.FailureCode = "generated_dataset_invalid"
	} else if err != nil {
		return fmt.Errorf("original generated dataset remains unconfirmed: %w", err)
	} else {
		result.Output, result.Slot, result.Coverage = record.Ref, "dataset", &coverage
		if coverage.Verified < coverage.Requested {
			result.FailureCode = "generated_partial"
		}
	}

	return o.release()
}

func (r *TrafficRuntime) publishCapture(cleanup context.Context, o nativeOutput) error {
	intent, ref, result, state := o.intent, o.ref, o.result, o.state
	collect := r.Collector.Collect
	if state.overlap.planned(intent.StepKey) {
		if !state.overlap.acknowledged {
			result.FailureCode = "normal_stop_not_confirmed"
			return o.release()
		}
		collect = r.Collector.CollectAfterStop
	}
	capture, err := collect(cleanup, intent, ref)
	if errors.Is(err, provider.ErrNoCompleteCapture) {
		result.FailureCode = "no_complete_capture"
	} else if errors.Is(err, artifact.ErrIntegrity) || errors.Is(err, provider.ErrInvalidCaptureOutput) {
		result.FailureCode = "capture_output_invalid"
	} else if err != nil {
		return fmt.Errorf("original capture remains unconfirmed: %w", err)
	} else {
		result.Output, result.Slot, result.FlowCount, result.StopReason = capture.Artifact.Ref, "capture", capture.FlowCount, capture.StopReason
	}
	return o.release()
}

func (r *TrafficRuntime) collectReplay(ctx context.Context, intent contract.OperationIntent, ref executor.ProcessRef, result *persistence.TrafficCompletion) error {
	output, summary, err := r.ReplayCollector.Collect(ctx, intent, ref)
	if errors.Is(err, provider.ErrInvalidReplayResult) {
		result.FailureCode = "replay_outcome_unknown"
		return nil
	}
	if err != nil {
		return fmt.Errorf("original replay result remains unconfirmed: %w", err)
	}
	result.Output, result.Slot = output.Ref, "result"
	result.Replay = &evaluation.ReplayCounts{}
	for _, row := range summary.Entries {
		switch {
		case row.State == "unknown":
			result.Replay.Unknown++
		case row.State == "not_sent":
			result.Replay.NotSent++
		case row.Status == row.ExpectedStatus:
			result.Replay.Matched++
		default:
			result.Replay.Mismatched++
		}
	}
	switch summary.Reason {
	case "invalid_sample":
		result.FailureCode = "invalid_replay_sample"
	case "request_outcome_unknown":
		result.FailureCode = "replay_outcome_unknown"
	}
	return nil
}
