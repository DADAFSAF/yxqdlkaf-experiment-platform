package planner

import (
	"errors"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestValidateRelationships(t *testing.T) {
	steps := []scenario.Step{
		{ID: "load", StopAfter: &scenario.Dependency{Step: "recover", Gate: scenario.AfterSuccess}},
		{ID: "recover",
			Dependencies: []scenario.Dependency{{Step: "load", Gate: scenario.WhileRunning}},
			Inputs:       map[string]scenario.Source{"load": {Step: "load", Output: "observation"}},
		},
	}
	outputs := map[string]map[string]Output{
		"load": {
			"observation": {Availability: DuringOperation},
			"summary":     {Availability: AfterExit, RequiredForSuccess: true},
		},
		"recover": nil,
	}
	if err := ValidateRelationships(steps, outputs); err != nil {
		t.Fatal(err)
	}

	steps[1].Inputs["load"] = scenario.Source{Step: "load", Output: "summary"}
	requireCycle(t, ValidateRelationships(steps, outputs), "load.output[summary]", "recover.start")

	steps[1].Inputs["load"] = scenario.Source{Step: "load", Output: "observation"}
	steps[1].Dependencies = append(steps[1].Dependencies, scenario.Dependency{Step: "reconcile", Gate: scenario.AfterSuccess})
	steps = append(steps, scenario.Step{
		ID:     "reconcile",
		Inputs: map[string]scenario.Source{"metrics": {Step: "load", Output: "summary"}},
	})
	outputs["reconcile"] = nil
	requireCycle(t, ValidateRelationships(steps, outputs), "load.request_stop", "load.output[summary]", "reconcile.start")
}

func TestSuccessAndCleanupUseIndependentPrerequisites(t *testing.T) {
	graph := make(waitGraph)
	err := graph.addStages("step", map[string]Output{
		"report": {Availability: AfterExit, RequiredForSuccess: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(graph[point("step", terminal)]) != 1 || len(graph[point("step", success)]) != 2 {
		t.Fatalf("unexpected completion prerequisites: %v", graph)
	}
}

func requireCycle(t *testing.T, err error, nodes ...string) {
	t.Helper()
	var diagnostic *RelationshipError
	if !errors.As(err, &diagnostic) || diagnostic.Field != "relationships" {
		t.Fatalf("expected wait cycle, got %v", err)
	}
	for _, node := range nodes {
		if !strings.Contains(diagnostic.Detail, node) {
			t.Errorf("missing %q in %v", node, diagnostic)
		}
	}
}
