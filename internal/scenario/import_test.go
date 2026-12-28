package scenario

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type templateStore struct {
	Store
	template Definition
	writes   int
}

func (s *templateStore) FindVersion(_ context.Context, r Ref) (Version, error) {
	if r != s.template.Ref {
		return Version{}, sql.ErrNoRows
	}
	return Version{Definition: s.template}, nil
}
func (s *templateStore) Append(_ context.Context, d Definition, _, _ string) (Version, error) {
	s.writes++
	return Version{Definition: d}, nil
}

func TestImportScoringReference(t *testing.T) {
	ref := Ref{ID: "template", Version: "v1"}
	task := Ref{ID: "task.http.execute", Version: "v1"}
	const source = `{"step":"agent","output":"records","optional":true}`
	store := &templateStore{template: Definition{Ref: ref, Name: "scores", ProjectID: "p", Steps: []Step{
		{ID: "agent", Capability: task},
		{ID: "judge", Capability: task, Dependencies: []Dependency{{Step: "agent", Gate: AfterSuccess}}, Parameters: map[string]json.RawMessage{"scoreFrom": []byte(source)}},
	}}}
	svc := Service{Store: store, MapStepReferences: map[Ref]StepReferenceMapper{task: func(params map[string]json.RawMessage, resolve func(string, Gate) string) error {
		if params["scoreFrom"] == nil {
			return nil
		}
		var source map[string]any
		if err := json.Unmarshal(params["scoreFrom"], &source); err != nil {
			return err
		}
		node, _ := source["step"].(string)
		key := resolve(node, AfterSuccess)
		if key == "" {
			return &FieldError{"parameters.scoreFrom.step", "missing connection"}
		}
		source["step"] = key
		raw, err := json.Marshal(source)
		params["scoreFrom"] = raw
		return err
	}}}
	for range 2 {
		steps, err := svc.ImportSteps(t.Context(), StepImport{Source: ref})
		if err != nil {
			t.Fatal(err)
		}
		checkImportedScore(t, steps[1], steps[0].ID)
	}
	req := StepImport{Source: ref, Include: []string{"judge"}}
	if _, err := svc.ImportSteps(t.Context(), req); err == nil {
		t.Fatal("implicit link to old task")
	}
	req.External = []Connection{{Node: "agent", Step: "local"}}
	steps, err := svc.ImportSteps(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	checkImportedScore(t, steps[0], "local")
	draft := Definition{ProjectID: "p", Name: "imported", Steps: append([]Step{{ID: "local", Capability: task}}, steps...)}
	if _, err := svc.Create(t.Context(), draft, "human"); err != nil {
		t.Fatal(err)
	}
	for _, dependencies := range [][]Dependency{nil, {{Step: "local", Gate: AfterTerminal}}} {
		draft.Steps[1].Dependencies = dependencies
		if _, err := svc.Create(t.Context(), draft, "human"); err == nil {
			t.Fatal("saved a scorer without its success dependency")
		}
	}
	if store.writes != 1 {
		t.Fatalf("unexpected draft writes: %d", store.writes)
	}
	if string(store.template.Steps[1].Parameters["scoreFrom"]) != source {
		t.Fatal("template mutated")
	}
}

func checkImportedScore(t *testing.T, step Step, want string) {
	t.Helper()
	var got struct {
		Step, Output string
		Optional     bool
	}
	if json.Unmarshal(step.Parameters["scoreFrom"], &got) != nil || got.Step != want || got.Output != "records" || !got.Optional || step.Dependencies[0].Step != want {
		t.Fatalf("wrong scoring source %+v", got)
	}
}

func TestIndependentTemplateInstances(t *testing.T) {
	ref := Ref{ID: "template", Version: "v1"}
	file := Ref{ID: "history", Version: "7"}
	store := &templateStore{template: Definition{Ref: ref, Name: "pair", ProjectID: "p", Steps: []Step{
		{ID: "capture", Capability: Ref{ID: "capture", Version: "v1"}, StopAfter: &Dependency{Step: "stop", Gate: AfterSuccess}},
		{ID: "stop", Capability: Ref{ID: "stop", Version: "v1"}, Dependencies: []Dependency{{Step: "capture", Gate: WhileRunning}}},
		{ID: "play", Capability: Ref{ID: "play", Version: "v1"}, Dependencies: []Dependency{{Step: "capture", Gate: AfterSuccess}}, Inputs: map[string]Source{"sample": {Step: "capture", Output: "capture"}, "history": {Artifact: &file}}},
	}}}
	svc := Service{Store: store}
	draft := Definition{ProjectID: "p", Name: "draft"}
	for range 2 {
		steps, err := svc.ImportSteps(t.Context(), StepImport{Source: ref})
		if err != nil {
			t.Fatal(err)
		}
		if steps[0].StopAfter.Step != steps[1].ID || steps[1].Dependencies[0].Step != steps[0].ID || steps[2].Inputs["sample"].Step != steps[0].ID || steps[2].Dependencies[0].Step != steps[0].ID || *steps[2].Inputs["history"].Artifact != file {
			t.Fatal("unmapped edge")
		}
		draft.Steps = append(draft.Steps, steps...)
	}
	if draft.Steps[0].Origin.Instance == draft.Steps[3].Origin.Instance || store.template.Steps[0].StopAfter.Step != "stop" {
		t.Fatal("shared template identity")
	}
	if _, err := svc.Create(t.Context(), draft, "api"); err != nil {
		t.Fatal(err)
	}
	// Explicit cross-instance selection survives save.
	src := draft.Steps[2].Inputs["sample"]
	src.Step = draft.Steps[3].ID
	draft.Steps[2].Inputs["sample"] = src
	if _, err := svc.Create(t.Context(), draft, "api"); err != nil {
		t.Fatal(err)
	}
	draft.Steps[3].Origin = draft.Steps[0].Origin
	if _, err := svc.Create(t.Context(), draft, "api"); err == nil {
		t.Fatal("duplicate node accepted")
	}
	draft.Steps = draft.Steps[:3]
	if _, err := svc.Create(t.Context(), draft, "api"); err == nil || store.writes != 2 {
		t.Fatal("dangling edge appended a version")
	}
	for _, req := range []StepImport{
		{Source: ref, Include: []string{"play"}}, {Source: ref, Include: []string{"capture", "capture"}},
		{Source: ref, Include: []string{"unknown"}}, {Source: ref, Include: []string{}},
		{Source: ref, Include: []string{"play"}, External: []Connection{{"capture", "a"}, {"capture", "b"}}},
	} {
		if _, err := svc.ImportSteps(t.Context(), req); err == nil {
			t.Fatalf("accepted invalid import %+v", req)
		}
	}
	steps, err := svc.ImportSteps(t.Context(), StepImport{Source: ref, Include: []string{"play"}, External: []Connection{{"capture", "other"}}})
	if err != nil || len(steps) != 1 || steps[0].Inputs["sample"].Step != "other" || steps[0].Dependencies[0].Step != "other" {
		t.Fatalf("external link: %v %v", steps, err)
	}
}

func TestImportedValuesDoNotAliasStoredOrSiblingSteps(t *testing.T) {
	ref := Ref{ID: "source", Version: "v1"}
	step := Step{ID: "item", Capability: Ref{ID: "task", Version: "v1"}, Parameters: map[string]json.RawMessage{"limit": []byte("123")},
		Inputs: map[string]Source{"left": {Artifact: &Ref{ID: "file", Version: "v1"}, Coverage: &contract.DatasetRequirement{MinRows: 1, RequiredKeys: []string{"a"}}}}}
	store := &templateStore{template: Definition{Ref: ref, Name: "source", ProjectID: "p", Steps: []Step{step}}}
	svc := Service{Store: store}
	get := func() Step {
		items, err := svc.ImportSteps(t.Context(), StepImport{Source: ref})
		if err != nil {
			t.Fatal(err)
		}
		return items[0]
	}
	a, b := get(), get()
	a.Parameters["limit"][0] = '9'
	a.Inputs["left"].Artifact.Version = "v2"
	a.Inputs["left"].Coverage.RequiredKeys[0] = "b"
	for _, other := range []Step{step, b} {
		if string(other.Parameters["limit"]) != "123" || other.Inputs["left"].Artifact.Version != "v1" || other.Inputs["left"].Coverage.RequiredKeys[0] != "a" {
			t.Fatal("import shares source data")
		}
	}
	store.template.Steps[0].Origin = &Origin{Source: ref, Instance: "recursive", Node: "item"}
	if _, err := svc.ImportSteps(t.Context(), StepImport{Source: ref}); err == nil {
		t.Fatal("recursive source accepted")
	}
}
