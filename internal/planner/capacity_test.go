package planner

import (
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestStartCapacity(t *testing.T) {
	step := func(id, executor string, deps ...string) ExecutionStep {
		s := ExecutionStep{ID: id}
		s.Binding.ExecutorImplementation.ID = executor
		for _, d := range deps {
			s.Dependencies = append(s.Dependencies, scenario.Dependency{Gate: scenario.WhileRunning, Step: d})
		}
		return s
	}
	a, b, c := step("a", "native"), step("b", "native", "a"), step("c", "native", "b")
	for _, tc := range []struct {
		name  string
		slots int
		steps []ExecutionStep
		want  string
	}{
		{"transitive", 2, []ExecutionStep{a, b, c}, "pool local requires 3 start slots for [a, b, c], available 2, short 1"},
		{"independent", 1, []ExecutionStep{a, step("b", "native")}, ""},
		{"shared", 4, []ExecutionStep{a, b, step("c", "native", "a"), step("d", "native", "b", "c")}, ""},
		{"shared-short", 3, []ExecutionStep{a, b, step("c", "native", "a"), step("d", "native", "b", "c")}, "requires 4"},
		{"short-http", 1, []ExecutionStep{a, step("b", "remote", "a"), step("c", "remote", "b")}, ""},
		{"indirect-local", 1, []ExecutionStep{a, step("b", "remote", "a"), c}, "requires 2"},
		{"short-in-shared-pool", 1, []ExecutionStep{a, step("b", "short", "a")}, "requires 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pools := map[string]StartCapacity{"native": {Pool: "local", Slots: tc.slots, UntilExit: true}, "remote": {Pool: "http", Slots: 1}, "short": {Pool: "local", Slots: tc.slots}}
			err := CheckStartCapacity(tc.steps, pools)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

// Even one-shot readiness forces overlap when normal stop must wait for
// the dependent's completion. A remote submit only needs its own HTTP slot.
func TestStopAfterCapacity(t *testing.T) {
	load := ExecutionStep{ID: "load", StopAfter: &scenario.Dependency{Step: "recover", Gate: scenario.AfterSuccess}}
	load.Binding.ExecutorImplementation.ID = "native"
	recoverStep := ExecutionStep{ID: "recover", Dependencies: []scenario.Dependency{{Step: "load", Gate: scenario.WhenReady}}}
	recoverStep.Binding.ExecutorImplementation.ID = "native"
	pools := map[string]StartCapacity{"native": {Pool: "process", Slots: 1, UntilExit: true}, "remote": {Pool: "http", Slots: 1}}
	err := CheckStartCapacity([]ExecutionStep{recoverStep, load}, pools)
	if err == nil || !strings.Contains(err.Error(), "pool process requires 2") || !strings.Contains(err.Error(), "short 1") {
		t.Fatalf("missing forced overlap: %v", err)
	}
	recoverStep.Binding.ExecutorImplementation.ID = "remote"
	if err := CheckStartCapacity([]ExecutionStep{recoverStep, load}, pools); err != nil {
		t.Fatal(err)
	}
}
