package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type templateBinding struct {
	Key          string                     `json:"step_key"`
	Origin       *scenario.Origin           `json:"origin"`
	Inputs       map[string]scenario.Source `json:"inputs"`
	Dependencies []scenario.Dependency      `json:"dependencies"`
}

func TestTemplateExpansionAndFreeze(t *testing.T) {
	h, _ := replayService(t, replaySettings(t, "http://127.0.0.1:18001/frozen", strings.Repeat("a", 64)))
	var source scenario.Version
	capture := map[string]any{"id": "capture", "target": "shop", "capability": contract.Ref{ID: "traffic.http.record", Version: "v1"}, "parameters": map[string]int{"durationSeconds": 2}}
	play := map[string]any{"id": "play", "target": "shop", "capability": contract.Ref{ID: "traffic.http.replay", Version: "v1"}, "parameters": map[string]int{"maxEntries": 2, "timeoutSeconds": 3}, "inputs": map[string]scenario.Source{"sample": {Step: "capture", Output: "capture"}}, "dependencies": []scenario.Dependency{{Step: "capture", Gate: scenario.AfterSuccess}}}
	template := map[string]any{"project_id": "shop", "name": "source", "steps": []any{capture, play}}
	replayCall(t, h, "scenarios", "", template, 201, &source)
	original := source.Definition.Ref
	var steps []scenario.Step
	for range 2 {
		var group struct{ Steps []scenario.Step }
		replayCall(t, h, "scenarios/import-steps", "", scenario.StepImport{Source: original}, 200, &group)
		if len(group.Steps) != 2 || group.Steps[1].Inputs["sample"].Step != group.Steps[0].ID {
			t.Fatal("leaked instance")
		}
		steps = append(steps, group.Steps...)
	}
	save := func(steps []scenario.Step, from *contract.Ref) scenario.Version {
		var saved scenario.Version
		replayCall(t, h, "scenarios", "", scenario.Definition{ProjectID: "shop", Name: "pair", Steps: steps, From: from}, 201, &saved)
		return saved
	}
	saved := save(steps, nil)
	preview := func(d scenario.Definition) planner.PlanRef {
		var plan struct {
			planner.PlanRef
			Bindings []templateBinding
		}
		replayCall(t, h, "plans", "", map[string]string{"scenario_id": d.Ref.ID, "scenario_version": d.Ref.Version}, 201, &plan)
		var read struct{ Steps []templateBinding }
		replayCall(t, h, "plans/"+plan.ID, "", nil, 200, &read)
		if !reflect.DeepEqual(plan.Bindings, read.Steps) || len(read.Steps) != len(d.Steps) {
			t.Fatal("preview and stored plan differ")
		}
		for i, b := range read.Steps {
			s := d.Steps[i]
			if b.Key != s.ID || b.Origin == nil || b.Origin.Source != original || !reflect.DeepEqual(b.Origin, s.Origin) || !reflect.DeepEqual(b.Inputs, s.Inputs) || !reflect.DeepEqual(b.Dependencies, s.Dependencies) {
				t.Fatalf("wrong frozen node %+v", b)
			}
		}
		return plan.PlanRef
	}
	first := preview(saved.Definition)
	template["base_version"] = original.Version
	capture["parameters"] = map[string]int{"durationSeconds": 3}
	replayCall(t, h, "scenarios/"+original.ID+"/versions", "", template, 201, nil)
	second := preview(saved.Definition)
	if first.ID == second.ID || first.Digest != second.Digest {
		t.Fatal("template update changed saved execution")
	}
	ref := saved.Definition.Ref
	path := "scenarios/" + ref.ID + "/versions"
	revise := func(items []scenario.Step, status int) *scenario.Version {
		var v scenario.Version
		replayCall(t, h, path, "", map[string]any{"base_version": ref.Version, "project_id": "shop", "name": "revision", "steps": items}, status, &v)
		return &v
	}
	revise(steps[1:], 422)
	old := steps[1].ID
	steps[1].ID = "renamed"
	revise(steps, 422)
	steps[1].ID = old
	prior := steps[3].Origin
	steps[3].Origin = steps[1].Origin
	revise(steps, 422)
	steps[3].Origin = prior
	steps[3].Inputs["sample"] = scenario.Source{Step: steps[0].ID, Output: "capture"}
	steps[2], steps[3] = steps[3], steps[2]
	revision := revise(steps, 201)
	cross := preview(revision.Definition)
	copy := save(revision.Definition.Steps, &revision.Definition.Ref)
	if copy.Definition.Ref.ID == ref.ID || preview(copy.Definition).Digest != cross.Digest {
		t.Fatal("copy changed execution")
	}
	var historical scenario.Version
	replayCall(t, h, path+"/"+ref.Version, "", nil, 200, &historical)
	if !reflect.DeepEqual(historical.Definition, saved.Definition) {
		t.Fatal("saved version changed")
	}
}
