package bootstrap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestDeploymentSlots(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindings.json")
	read := func(body string) (*config.PreviewSettings, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return config.ReadPreviewSettings(path)
	}
	for _, bad := range []string{`{"process_slots":{"stop":0}}`, `{"harness":{"http_slots":{"start":-1}}}`, `{"harness":{"http_slots":{"inspect":65536}}}`, `{"process_slots":{"unknown":1}}`} {
		if _, err := read(bad); err == nil {
			t.Fatalf("accepted invalid declaration %s", bad)
		}
	}
	settings, err := read(`{"process_slots":{"start":2},"harness":{"http_slots":{"inspect":3,"stop":2}}}`)
	if err != nil {
		t.Fatal(err)
	}
	if a, b, c, err := settings.ProcessSlots.Limits(); err != nil || a != 2 || b != 1 || c != 1 {
		t.Fatal("unexpected native limits")
	}
	if a, b, c, err := settings.Harness.HTTPSlots.Limits(); err != nil || a != 1 || b != 3 || c != 2 {
		t.Fatal("unexpected HTTP limits")
	}
}

func TestRecordingCapacityBeforeReadiness(t *testing.T) {
	reg := config.Registration{ID: "fixture", Authority: "fixture", Revision: "1"}
	settings := config.PreviewSettings{Location: reg, RecordingToolSHA256: strings.Repeat("a", 64), Targets: []config.HTTPTarget{{Registration: reg, ProjectID: "shop", URL: "https://fixture.invalid"}}}
	step := planner.ExecutionStep{ID: "one", Capability: recordingRef, Target: targetIdentity(reg)}
	step.Binding.ExecutorImplementation.ID = capability.NativeExecutor
	next := step
	next.ID = "two"
	next.Dependencies = []scenario.Dependency{{Step: "one", Gate: scenario.WhileRunning}}
	plan := planner.Execution{ProjectID: "shop", Steps: []planner.ExecutionStep{step, next}}
	for n, want := range map[uint16]string{1: "short 1", 2: "no ready evidence"} {
		settings.ProcessSlots.Start = &n
		d, err := validateRecordingDeployment(settings)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.checkExecution(t.Context(), plan); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("capacity %d expected %q, got %v", n, want, err)
		}
		if n == 2 {
			first, second := step, next
			first.StopAfter = &scenario.Dependency{Step: second.ID, Gate: scenario.AfterSuccess}
			second.Dependencies = []scenario.Dependency{{Step: first.ID, Gate: scenario.WhenReady}}
			bounded := planner.Execution{ProjectID: plan.ProjectID, Steps: []planner.ExecutionStep{first, second}}
			if err := d.checkExecution(t.Context(), bounded); err == nil || !strings.Contains(err.Error(), "no normal stop operation") {
				t.Fatalf("accepted forced shutdown as normal stop: %v", err)
			}
		}
	}
}

func TestCaptureOpenOverlapAdmission(t *testing.T) {
	capture := planner.ExecutionStep{ID: "capture", Capability: contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}}
	capture.Binding.ExecutorImplementation.ID = capability.NativeExecutor
	capture.Target.ResourceID = "source"
	task := planner.ExecutionStep{ID: "task", Capability: capability.HTTPTaskRef, AdapterContract: contract.Ref{ID: capability.HTTPTaskAdapter, Version: "v1"}, Dependencies: []scenario.Dependency{{Step: "capture", Gate: scenario.WhileRunning}}}
	task.Target.ResourceID = "agent"
	task.Binding.ExecutorImplementation.ID = "remote-task"
	d := recordingDeployment{
		pools:   map[string]planner.StartCapacity{capability.NativeExecutor: {Pool: "native", Slots: 1, UntilExit: true}, "remote-task": {Pool: "remote", Slots: 1}},
		targets: map[string]config.HTTPTarget{"source": {ProjectID: "shop"}},
		tasks:   map[string]config.HTTPTask{"agent": {ProjectID: "shop"}},
	}
	plan := planner.Execution{ProjectID: "shop", Steps: []planner.ExecutionStep{task, capture}}
	if err := d.checkExecution(t.Context(), plan); err == nil {
		t.Fatal("missing evidence accepted")
	}
	plan.Steps[1].Binding.Readiness = contract.CaptureOpenV1
	if err := d.checkExecution(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	plan.Steps[0].Binding.InspectOnly = true
	if err := d.checkExecution(t.Context(), plan); err == nil {
		t.Fatal("accepted child without stop")
	}
	plan.Steps[0].Binding.InspectOnly = false
	plan.Steps[1].StopAfter = &scenario.Dependency{Step: task.ID, Gate: scenario.AfterSuccess}
	if err := d.checkExecution(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	plan.Steps[1].StopAfter.Gate = scenario.WhenReady
	if err := d.checkExecution(t.Context(), plan); err == nil {
		t.Fatal("premature stop accepted")
	}
	plan.Steps[1].StopAfter = nil
	plan.Steps[1].Capability.ID = capability.HTTPReplayID
	if err := d.checkExecution(t.Context(), plan); err == nil {
		t.Fatal("replay treated as capture")
	}
}
