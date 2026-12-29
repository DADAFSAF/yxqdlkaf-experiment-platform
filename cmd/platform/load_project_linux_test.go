package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestK6ProjectCopy(t *testing.T) { testK6(t, "project_copy") }

func runCopyLoad(t *testing.T, h http.Handler, key string, plan planner.PlanRef) (persistence.ReportView, evaluation.Evidence) {
	t.Helper()
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", key, map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	result := awaitReplay(t, h, run.ID)
	if result.RunStatus != "completed" || len(result.Evidence) != 1 || result.Evidence[0].Status != "verified" {
		t.Fatalf("run %s status=%s evidence=%+v", run.ID, result.RunStatus, result.Evidence)
	}
	var report persistence.ReportView
	replayCall(t, h, "runs/"+run.ID+"/report", "", nil, 200, &report)
	if report.RunID != run.ID || report.ID == "" || report.Version == "" {
		t.Fatal("missing published report identity")
	}
	return report, result.Evidence[0].Evidence
}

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
	save := func(project, endpoint string, input contract.Ref, from *contract.Ref, sourceRun string) scenario.Version {
		t.Helper()
		step := map[string]any{"id": "load", "target": endpoint, "capability": capability.HTTPLoadRef, "parameters": controls,
			"inputs": map[string]any{"sample": scenario.Source{Artifact: &input}}}
		draft := map[string]any{"name": "load copy", "project_id": project, "steps": []any{step}}
		if from != nil {
			draft["from"] = from
			draft["from_run_id"] = sourceRun
		}
		var version scenario.Version
		replayCall(t, h, "scenarios", "", draft, 201, &version)
		return version
	}
	source := save("shop", "api", first.Ref, nil, "").Definition.Ref
	var original planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": source.ID, "scenario_version": source.Version}, 201, &original)
	aReport, aProof := runCopyLoad(t, h, "test:project-original", original)
	measured, other := oldHits.Load(), oldOther.Load()
	if measured == 0 || hits.Load() != 0 {
		t.Fatal("original run must send traffic only to the original project")
	}
	copyPlan := func(endpoint string, input contract.Ref, field string) planner.PlanRef {
		t.Helper()
		copied := save("second", endpoint, input, &source, aReport.RunID).Definition
		if copied.Ref.ID == source.ID || copied.From == nil || *copied.From != source || copied.ProjectID != "second" || copied.FromRunID != aReport.RunID {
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
	if hits.Load() != 0 || oldHits.Load() != measured || oldOther.Load() != other {
		t.Fatal("preview contacted a target")
	}
	plan := copyPlan("second-api", second.Ref, "")
	frozen, err := (persistence.Plans{DB: db}).Find(t.Context(), plan.ID)
	proxyOK(t, err)
	step := frozen.Execution.Steps[0]
	if frozen.Execution.ProjectID != "second" || step.Target.ResourceID != b.ID || step.Inputs["sample"].Artifact == nil || *step.Inputs["sample"].Artifact != second.Ref {
		t.Fatal("incorrect frozen bindings")
	}
	bReport, bProof := runCopyLoad(t, h, "test:project-copy", plan)
	if hits.Load() == 0 || oldHits.Load() != measured || oldOther.Load() != other || aProof.File == bProof.File || aReport.RunID == bReport.RunID {
		t.Fatal("copy must use an independent target, Run and summary")
	}
	var owned bool
	proxyOK(t, db.QueryRowContext(t.Context(), "SELECT EXISTS(SELECT FROM artifacts WHERE producer_run=$1 AND file_id=$2 AND version=$3 AND producer_output='summary')", bReport.RunID, bProof.File.ID, bProof.File.Version).Scan(&owned))
	if !owned {
		t.Fatal("report evidence does not belong to the copied run")
	}
	checkReport := func(saved persistence.ReportView, proof, foreign evaluation.Evidence) {
		t.Helper()
		base := "runs/" + saved.RunID
		var current persistence.ReportView
		replayCall(t, h, base+"/report?version="+saved.Version, "", nil, 200, &current)
		if current.ID != saved.ID || current.RunID != saved.RunID || current.Version != saved.Version || !bytes.Equal(current.Body, saved.Body) {
			t.Fatal("historical report changed after copying")
		}
		scope := "?report_id=" + saved.ID + "&report_version=" + saved.Version
		replayCall(t, h, base+"/evidence/"+proof.ID+scope, "", nil, 200, nil)
		replayCall(t, h, base+"/evidence/"+foreign.ID+scope, "", nil, 404, nil)
	}
	checkReport(aReport, aProof, bProof)
	checkReport(bReport, bProof, aProof)
}
