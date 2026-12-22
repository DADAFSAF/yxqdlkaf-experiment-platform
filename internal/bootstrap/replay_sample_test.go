package bootstrap

import (
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
	"testing"
)

func TestReplaySampleRequiresExactRecordingVersion(t *testing.T) {
	replay := planner.ExecutionStep{ID: "replay", Inputs: map[string]scenario.Source{"sample": {Step: "record", Output: "capture"}}}
	plan := planner.Execution{Steps: []planner.ExecutionStep{{ID: "record", Capability: contract.Ref{ID: capability.HTTPRecordID, Version: "v2"}}, replay}}
	d := recordingDeployment{}
	if err := d.checkReplaySample(t.Context(), plan, replay); err == nil {
		t.Fatal("accepted unsupported recording version")
	}
	plan.Steps[0].Capability.Version = "v1"
	if err := d.checkReplaySample(t.Context(), plan, replay); err != nil {
		t.Fatal(err)
	}
}
