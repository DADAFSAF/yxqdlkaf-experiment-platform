package scenario

import (
	"encoding/json"
	"testing"
)

func TestDefinitionCopyProject(t *testing.T) {
	source := Definition{
		Ref:       Ref{ID: "source", Version: "v1"},
		ProjectID: "infra/project:01",
		From:      &Ref{ID: "ancestor", Version: "v1"},
		FromRunID: "ancestor-run",
		Steps:     []Step{{ID: "prepare"}},
	}
	ref := Ref{ID: "copy", Version: "v1"}
	sameProject, err := source.Copy(ref)
	if err != nil {
		t.Fatal(err)
	}
	if sameProject.ProjectID != source.ProjectID || sameProject.From == nil || *sameProject.From != source.Ref {
		t.Fatalf("copy lost original association or provenance: %+v", sameProject)
	}
	otherProject, err := source.CopyToProject(ref, "infra/project:02")
	if err != nil {
		t.Fatal(err)
	}
	for _, copy := range []Definition{sameProject, otherProject} {
		if copy.FromRunID != "" || copy.From == nil || *copy.From != source.Ref {
			t.Errorf("indirect Run lineage leaked: %+v", copy)
		}
	}
	if source.FromRunID != "ancestor-run" || source.From.ID != "ancestor" {
		t.Fatal("source lineage changed")
	}
	otherProject.Steps[0].ID = "changed"
	if otherProject.ProjectID != "infra/project:02" || source.ProjectID != "infra/project:01" || source.Steps[0].ID != "prepare" {
		t.Fatalf("copy changed the source or failed to set the destination: %+v, %+v", source, otherProject)
	}
	if _, err := source.Copy(Ref{ID: source.Ref.ID, Version: "v2"}); err == nil {
		t.Fatal("copy accepted a new version of the original scenario")
	}
}

func TestDefinitionRequiresProjectWhenCopying(t *testing.T) {
	var draft Definition
	if err := json.Unmarshal([]byte(`{"ref":{"id":"old-draft","version":"v1"}}`), &draft); err != nil {
		t.Fatal(err)
	}
	ref := Ref{ID: "copy", Version: "v1"}
	if _, err := draft.Copy(ref); err == nil {
		t.Fatal("copy accepted a draft without a project")
	}
	for _, projectID := range []string{"", " ", " project"} {
		if _, err := draft.CopyToProject(ref, projectID); err == nil {
			t.Errorf("copy accepted invalid project ID %q", projectID)
		}
	}
	copied, err := draft.CopyToProject(ref, "infra-project")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(copied)
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]json.RawMessage
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if got := string(stored["project_id"]); got != `"infra-project"` {
		t.Errorf("project_id = %s", got)
	}
}
