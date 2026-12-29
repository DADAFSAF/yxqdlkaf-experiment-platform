package evaluation

import (
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// InitialRuleV1 resolves the report contract from the bound adapters, including
// equivalent capability declarations. Priority is independent of step order.
// Keep this policy for older plans that predate the explicit rule field.
func InitialRuleV1(steps []planner.ExecutionStep) string {
	var generate, load, datasetLoad, replay, task bool
	for _, s := range steps {
		switch s.AdapterContract.ID {
		case capability.ComparisonAdapter:
			return ComparisonRule
		case capability.GeneratorImplementation:
			generate = true
		case capability.HTTPLoadAdapter:
			if _, consumes := s.Inputs["dataset"]; consumes {
				datasetLoad = true
			}
			load = true
		case capability.HTTPReplayAdapter:
			replay = true
		case capability.HTTPTaskAdapter:
			task = true
		}
	}
	switch {
	case datasetLoad:
		return LoadRule
	case generate:
		return GenerationRule
	case load:
		return LoadRule
	case replay:
		return TrafficRule
	case task:
		return HTTPTaskRule
	default:
		return RecordingRule
	}
}
