package runtime

import (
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// The adapter revision owns the paired live and recovery hooks. A new capability
// using an existing adapter does not introduce a scheduler or recovery branch.
var adapterPolicies = map[contract.Ref]stepPolicy{
	{ID: capability.HTTPTaskAdapter, Version: "v1"}:         {validateLink: validTaskLink, sustain: sustainTask, lookupByOperation: true, bindScore: capability.BindTaskScore, identify: capability.IdentifyHTTPTask, remote: (*TrafficRuntime).collectHTTPTask, recoverStep: recoverHTTPTask},
	{ID: capability.HTTPRecordAdapter, Version: "v1"}:       {validateLink: validCaptureLink, sustain: sustainCapture, exclusive: "recording-listener", native: nativePolicy{collect: (*TrafficRuntime).publishCapture, interrupted: "recording_interrupted", keepOnCancel: true}},
	{ID: capability.HTTPReplayAdapter, Version: "v1"}:       {bind: capability.BindReplayInput, replay: true, native: nativePolicy{collect: (*TrafficRuntime).publishReplay, interrupted: "replay_outcome_unknown"}},
	{ID: capability.GeneratorImplementation, Version: "v1"}: {publicationReview: true, recoverStep: datasetRecovery.recover, native: nativePolicy{collect: (*TrafficRuntime).publishDataset, interrupted: "generation_interrupted"}},
	{ID: capability.ComparisonAdapter, Version: "v1"}:       {bind: bindComparisonIntent, publicationReview: true, recoverStep: comparisonRecovery.recover, native: nativePolicy{collect: (*TrafficRuntime).publishComparison, interrupted: "comparison_interrupted"}},
	{ID: capability.HTTPLoadAdapter, Version: "v1"}:         {validateLink: validLoadLink, sustain: sustainLoad, recoverStep: recoverMeasuredLoad, native: nativePolicy{collect: (*TrafficRuntime).publishLoad, wait: (*TrafficRuntime).waitLoad, failure: loadFailure, retainRecoveredWorkspace: true}},
	{ID: capability.LatencyAdapter, Version: "v1"}:          {requiredSource: contract.Ref{ID: capability.HTTPLoadAdapter, Version: "v1"}, identify: BindLatencyRule, prepared: (*TrafficRuntime).executeLatency, recoverStep: recoverIntervention},
}

// Original identities remain resolvable for recorded work without a new catalog.
var originalSteps = StepPolicies{adapters: map[contract.Ref]contract.Ref{
	capability.HTTPTaskRef:                       {ID: capability.HTTPTaskAdapter, Version: "v1"},
	{ID: capability.HTTPRecordID, Version: "v1"}: {ID: capability.HTTPRecordAdapter, Version: "v1"},
	{ID: capability.HTTPReplayID, Version: "v1"}: {ID: capability.HTTPReplayAdapter, Version: "v1"},
	capability.GeneratorRef:                      {ID: capability.GeneratorImplementation, Version: "v1"},
	capability.ComparisonRef:                     {ID: capability.ComparisonAdapter, Version: "v1"},
	capability.HTTPLoadRef:                       {ID: capability.HTTPLoadAdapter, Version: "v1"},
	capability.NetworkLatencyRef:                 {ID: capability.LatencyAdapter, Version: "v1"},
}}

func retiredTool(binding planner.ExecutionBinding) bool {
	for _, ref := range []contract.Ref{binding.Provider, binding.ProviderImplementation} {
		if contract.RetiredProvider(ref.ID) {
			return true
		}
	}
	return contract.RetiredExecutor(binding.ExecutorImplementation.ID)
}

func OriginalStep(ref, key contract.Ref) bool {
	original, ok := originalSteps.adapters[ref]
	return ok && original == key
}
