package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestK6ProjectCopy(t *testing.T) { testK6(t, "project_copy") }

func checkLoadProjectCopy(t *testing.T, settings config.DatabaseSettings, first k6Sample, controls capability.LoadControls, oldHits, oldOther *atomic.Int32) {
	t.Helper()
	preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
	proxyOK(t, err)
	var second k6Sample
	func() {
		h, db, err := configureService(t.Context(), settings, false)
		proxyOK(t, err)
		defer db.Close()
		defer h.(*serviceWithShutdown).Shutdown()
		replayCall(t, h, "load-datasets?project_id=second", "load-second", []byte("second-input"), 201, &second)
	}()
	if !second.Ref.Valid() || second.Ref == first.Ref {
		t.Fatal("expected distinct inputs")
	}
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/measured" {
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "second-input" {
				t.Error("wrong project payload")
			}
			hits.Add(1)
		}
		w.WriteHeader(204)
	}))
	defer target.Close()
	b := preview.Load.Targets[0]
	b.ID, b.ProjectID, b.URL = "misconfigured", "second", target.URL+"/measured"
	// An operator can accidentally register the old project's exact file.
	preview.Load.Targets = append(preview.Load.Targets, b)
	b.ID = "second-api"
	b.Sample = config.LoadAsset{ID: second.Ref.ID, Version: second.Ref.Version, SHA256: second.SHA256}
	preview.Load.Targets = append(preview.Load.Targets, b)
	settings.PreviewBindingsPath = replayConfig(t, preview)
	h, db := replayService(t, settings)
	save := func(project, endpoint string, input contract.Ref, from *contract.Ref) scenario.Version {
		t.Helper()
		step := map[string]any{"id": "load", "target": endpoint, "capability": capability.HTTPLoadRef, "parameters": controls,
			"inputs": map[string]any{"sample": scenario.Source{Artifact: &input}}}
		draft := map[string]any{"name": "load copy", "project_id": project, "steps": []any{step}}
		if from != nil {
			draft["from"] = from
		}
		var version scenario.Version
		replayCall(t, h, "scenarios", "", draft, 201, &version)
		return version
	}
	source := save("shop", "api", first.Ref, nil).Definition.Ref
	copyPlan := func(endpoint string, input contract.Ref, field string) planner.PlanRef {
		t.Helper()
		copied := save("second", endpoint, input, &source).Definition
		if copied.Ref.ID == source.ID || copied.From == nil || *copied.From != source || copied.ProjectID != "second" {
			t.Fatal("copy lost source or project")
		}
		req := map[string]string{"scenario_id": copied.Ref.ID, "scenario_version": copied.Ref.Version}
		if field != "" {
			var rejection struct {
				Code, Field string
				Step        string `json:"step_key"`
			}
			replayCall(t, h, "plans", "", req, 422, &rejection)
			if rejection.Code != "invalid_plan" || rejection.Step != "load" || rejection.Field != field {
				t.Fatalf("expected %s, got %+v", field, rejection)
			}
			return planner.PlanRef{}
		}
		var plan planner.PlanRef
		replayCall(t, h, "plans", "", req, 201, &plan)
		return plan
	}
	copyPlan("api", first.Ref, "target")
	copyPlan("second-api", first.Ref, "inputs.sample")
	copyPlan("misconfigured", first.Ref, "inputs.sample")
	if hits.Load()+oldHits.Load()+oldOther.Load() != 0 {
		t.Fatal("preview contacted a target")
	}
	plan := copyPlan("second-api", second.Ref, "")
	frozen, err := (persistence.Plans{DB: db}).Find(t.Context(), plan.ID)
	proxyOK(t, err)
	step := frozen.Execution.Steps[0]
	if frozen.Execution.ProjectID != "second" || step.Target.ResourceID != b.ID || step.Inputs["sample"].Artifact == nil || *step.Inputs["sample"].Artifact != second.Ref {
		t.Fatal("incorrect frozen bindings")
	}
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", "test:project-copy", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	result := awaitReplay(t, h, run.ID)
	if result.RunStatus != "completed" || len(result.Evidence) != 1 || hits.Load() == 0 || oldHits.Load()+oldOther.Load() != 0 {
		t.Fatalf("status=%s evidence=%d new hits=%d old hits=%d", result.RunStatus, len(result.Evidence), hits.Load(), oldHits.Load()+oldOther.Load())
	}
	var owned bool
	proxyOK(t, db.QueryRowContext(t.Context(), "SELECT EXISTS(SELECT FROM artifacts WHERE producer_run=$1 AND file_id=$2 AND version=$3 AND producer_output='summary')", run.ID, result.Evidence[0].File.ID, result.Evidence[0].File.Version).Scan(&owned))
	if !owned {
		t.Fatal("report evidence does not belong to the copied run")
	}
}
