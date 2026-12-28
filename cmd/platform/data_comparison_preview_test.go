package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

func TestComparisonPreviewPinsProjectArtifactVersions(t *testing.T) {
	digest := strings.Repeat("b", 64)
	settings := replaySettings(t, "http://127.0.0.1:18001/frozen", digest)
	preview := config.PreviewSettings{
		Location: config.Registration{Authority: "infra", ID: "local", Revision: "r1"},
		Comparison: &config.ComparisonSettings{ToolSHA256: digest, Targets: []config.ComparisonTarget{
			{Registration: config.Registration{Authority: "infra", ID: "workspace", Revision: "r2"}, ProjectID: "shop"},
		}},
	}
	settings.PreviewBindingsPath = replayConfig(t, preview)
	handler, db := replayService(t, settings)
	index := persistence.ArtifactIndex{DB: db}
	store, err := artifact.OpenLocalStore(settings.ArtifactRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	publisher, err := artifact.NewPublisher(store, index)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(key, project string, kind contract.Ref) contract.Ref {
		t.Helper()
		record, err := publisher.Publish(t.Context(), artifact.PublicationSpec{
			Identity: artifact.PublicationIdentity{UploadKey: key}, Kind: kind, ProjectID: project,
		}, strings.NewReader("{\"id\":\"001\"}\n"), 100)
		if err != nil {
			t.Fatal(err)
		}
		return record.Ref
	}
	left := publish("left", "shop", capability.ComparisonInputRef)
	right := publish("right", "shop", capability.ComparisonInputRef)
	foreign := publish("foreign", "other", capability.ComparisonInputRef)
	wrongKind := publish("http", "shop", contract.Ref{ID: "http-capture", Version: "v1"})
	const mapping = `{"keys":[{"left":"id","right":"id","type":"string"}]}`
	prepare := func(left, right contract.Ref, mapping, target string, status int, out any) {
		t.Helper()
		step := map[string]any{"id": "diff", "capability": capability.ComparisonRef, "target": target,
			"parameters": map[string]any{"mapping": json.RawMessage(mapping)},
			"inputs":     map[string]any{"left": map[string]any{"artifact": left}, "right": map[string]any{"artifact": right}}}
		var scene struct{ Configuration struct{ Ref contract.Ref } }
		replayCall(t, handler, "scenarios", "", map[string]any{"project_id": "shop", "name": "compare", "steps": []any{step}}, 201, &scene)
		replayCall(t, handler, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, status, out)
	}
	var plan planner.PlanRef
	prepare(left, right, mapping, "workspace", 201, &plan)
	frozen, err := (persistence.Plans{DB: db}).Find(t.Context(), plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if frozen.Execution.Eligibility != planner.PreviewOnly {
		t.Fatal("unbound comparison was executable")
	}
	step := frozen.Execution.Steps[0]
	var intent struct {
		Mapping capability.ComparisonMapping `json:"mapping"`
	}
	if err := json.Unmarshal(step.Intent, &intent); err != nil {
		t.Fatal(err)
	}
	want := capability.ComparisonField{Left: "id", Right: "id", Type: "string"}
	if *step.Inputs["left"].Artifact != left || *step.Inputs["right"].Artifact != right || step.Target.Revision != "r2" ||
		step.Binding.ToolArtifactSHA256 != digest || step.Binding.SupportArtifactSHA256 == "" ||
		len(intent.Mapping.Keys) != 1 || intent.Mapping.Keys[0] != want {
		t.Fatalf("incorrect frozen comparison: %+v", step)
	}
	for _, tc := range []struct {
		name            string
		left, right     contract.Ref
		mapping, target string
		field           string
	}{
		{"cross_project", left, foreign, mapping, "workspace", "inputs.right"},
		{"wrong_type", wrongKind, right, mapping, "workspace", "inputs.left"},
		{"unknown_version", contract.Ref{ID: left.ID, Version: "999"}, right, mapping, "workspace", "inputs.left"},
		{"invalid_key_type", left, right, `{"keys":[{"left":"id","right":"id","type":"number"}]}`, "workspace", "parameters.mapping"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rejection struct{ Field string }
			prepare(tc.left, tc.right, tc.mapping, tc.target, 422, &rejection)
			if rejection.Field != tc.field {
				t.Fatalf("unexpected rejection %+v", rejection)
			}
		})
	}
	catalog, err := bootstrap.LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if err := bootstrap.ValidateTrafficPlan(t.Context(), catalog, preview, index, frozen); !errors.Is(err, runtime.ErrUnsupportedPlan) {
		t.Fatalf("preview-only comparison became executable: %v", err)
	}
}
