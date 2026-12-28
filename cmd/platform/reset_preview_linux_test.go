package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func resetApproval() *config.ResetApproval {
	reg := func(id string) config.Registration {
		return config.Registration{Authority: "infra", ID: id, Revision: "r1"}
	}
	return &config.ResetApproval{Registration: reg("grant"), Volume: "ubuntu_root", BindingSHA256: strings.Repeat("af", 32),
		ExclusiveLease: reg("lease"), StorageClearance: reg("clearance"), Baseline: reg("baseline"), ResetBudgetMS: 120000, CheckBudgetMS: 15000}
}

func resetSelection(target config.LoadTarget) scenario.ResetRequest {
	ref := func(r config.Registration) contract.Ref { return contract.Ref{ID: r.ID, Version: r.Revision} }
	return scenario.ResetRequest{Step: "load", Target: ref(target.Registration), Machine: ref(target.Machine), Scope: ref(target.ResetScope), Approval: ref(target.ResetApproval.Registration)}
}

// Reproduce an archived preview in an isolated database. Production can
// read this plan, but cannot create it or turn it into an executable plan.
func archivedResetPreview(t *testing.T, settings config.DatabaseSettings, db *sql.DB) http.Handler {
	t.Helper()
	directory, err := bootstrap.LoadCatalog()
	proxyOK(t, err)
	deployment, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
	proxyOK(t, err)
	freezer := planner.Freezer{Store: persistence.Plans{DB: db}, CurrentGeneration: func(context.Context) (string, error) { return settings.Generation, nil }}
	service, err := bootstrap.RecordingPreview(directory, persistence.Scenarios{DB: db}, freezer, *deployment, previewFiles{ArtifactIndex: persistence.ArtifactIndex{DB: db}})
	proxyOK(t, err)
	mux := http.NewServeMux()
	proxyOK(t, transport.RegisterPreview(mux, directory, service, bootstrap.DefaultRecordingBudgetMS, false))
	return mux
}

func TestResetPreview(t *testing.T) {
	rejectTraffic := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("preview performed a remote operation") })
	target := httptest.NewServer(rejectTraffic)
	defer target.Close()
	settings, preview, params := loadFixture(t, target.URL)
	grant := resetApproval()
	grant.ExpectedMount = &contract.ResetBaseline{RootUUID: "private-root-uuid", MountStatus: "root_lvm"}
	preview.Load.Targets[0].ResetApproval = grant
	settings.PreviewBindingsPath = replayConfig(t, preview)
	h, db := replayService(t, settings)
	archive := archivedResetPreview(t, settings, db)
	selection := resetSelection(preview.Load.Targets[0])
	step := map[string]any{"id": "load", "target": "api", "capability": capability.HTTPLoadRef, "parameters": params,
		"inputs": map[string]any{"sample": map[string]any{"artifact": contract.Ref{ID: "dataset", Version: "v2"}}}}
	save := func(r *scenario.ResetRequest) map[string]string {
		t.Helper()
		draft := map[string]any{"project_id": "shop", "name": "bench", "steps": []any{step}}
		if r != nil {
			draft["reset"] = r
		}
		var scene struct{ Configuration struct{ Ref contract.Ref } }
		replayCall(t, h, "scenarios", "", draft, 201, &scene)
		return map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}
	}
	for _, change := range []func(*scenario.ResetRequest){
		func(r *scenario.ResetRequest) { r.Machine.Version = "r2" },
		func(r *scenario.ResetRequest) { r.Target.Version = "r2" },
		func(r *scenario.ResetRequest) { r.Scope.Version = "r2" },
		func(r *scenario.ResetRequest) { r.Approval.Version = "r2" },
	} {
		bad := selection
		change(&bad)
		var rejection struct {
			Code, Field string
			Step        string `json:"step_key"`
		}
		replayCall(t, archive, "plans", "", save(&bad), 422, &rejection)
		if rejection.Code != "invalid_plan" || rejection.Field != "reset" || rejection.Step != "load" {
			t.Fatalf("unlocalized rejection %+v", rejection)
		}
	}
	type projection struct {
		planner.PlanRef
		Reset *planner.ResetView
	}
	// A registered alternative on the same machine is still a different target.
	src := save(&selection)
	var copyError struct{ Field string }
	replayCall(t, h, "scenarios", "", map[string]any{
		"project_id": "other", "name": "copy", "steps": []any{step}, "reset": selection,
		"from": contract.Ref{ID: src["scenario_id"], Version: src["scenario_version"]},
	}, 422, &copyError)
	if copyError.Field != "reset.approval" {
		t.Fatalf("project copy: %+v", copyError)
	}
	request := map[string]any{"scenario_id": src["scenario_id"], "scenario_version": src["scenario_version"],
		"target_overrides": map[string]string{"load": "other-service"}}
	var rejection struct{ Field string }
	replayCall(t, archive, "plans", "", request, 422, &rejection)
	if rejection.Field != "reset" {
		t.Fatalf("target override lost reset guard: %+v", rejection)
	}
	// This alternative has matching machine and scope registrations but no grant.
	other := selection
	other.Target.ID = "other-service"
	step["target"] = other.Target.ID
	unapproved := save(&other)
	step["target"] = selection.Target.ID
	rejection.Field = ""
	replayCall(t, archive, "plans", "", unapproved, 422, &rejection)
	if rejection.Field != "reset" {
		t.Fatalf("missing approval: %+v", rejection)
	}
	var ordinary projection
	replayCall(t, h, "plans", "", save(nil), 201, &ordinary)
	if ordinary.Reset != nil {
		t.Fatal("deployment approval implicitly requested reset")
	}
	var missing struct {
		Field string
		Step  string `json:"step_key"`
	}
	replayCall(t, h, "plans", "", src, 422, &missing)
	var count int
	proxyOK(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM plans").Scan(&count))
	if missing.Field != "reset" || missing.Step != "load" || count != 1 {
		t.Fatalf("unexpected reset preview: %+v plans=%d", missing, count)
	}
	var raw json.RawMessage
	replayCall(t, archive, "plans", "", src, 201, &raw)
	read := func() projection {
		t.Helper()
		var view projection
		if err := json.Unmarshal(raw, &view); err != nil || bytes.Contains(raw, []byte(grant.BindingSHA256)) || bytes.Contains(raw, []byte("private-root-uuid")) || bytes.Contains(raw, []byte("expected_mount")) {
			t.Fatalf("invalid or private plan response: %v", err)
		}
		return view
	}
	plan := read()
	r := plan.Reset
	if r == nil || r.Request != selection || r.ResetBudgetMS != grant.ResetBudgetMS || r.CheckBudgetMS != grant.CheckBudgetMS || len(r.Evidence) != 2 ||
		r.Evidence[0].Destination != "artifact" || r.Evidence[0].Contract != (contract.Ref{ID: "load-summary", Version: "v1"}) ||
		r.Evidence[1].Destination != "run_events" || r.Evidence[1].Contract != (contract.Ref{ID: "load-window", Version: "v1"}) {
		t.Fatalf("incomplete preview %+v", r)
	}
	replayCall(t, h, "plans/"+plan.ID, "", nil, 200, &raw)
	if !reflect.DeepEqual(read().Reset, r) {
		t.Fatal("reset lost in plan history")
	}
	fault := map[string]any{"id": "delay", "target": "response-route", "capability": capability.NetworkLatencyRef,
		"parameters":   map[string]any{"latencyMs": 100, "durationSeconds": 8, "recoveryMs": 3000},
		"dependencies": []any{map[string]string{"step": "load", "gate": "while_running"}}}
	var paired struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": "paired", "reset": selection, "steps": []any{fault, step}}, 201, &paired)
	replayCall(t, archive, "plans", "", map[string]string{"scenario_id": paired.Configuration.Ref.ID, "scenario_version": paired.Configuration.Ref.Version}, 201, &raw)
	if !reflect.DeepEqual(read().Reset, r) {
		t.Fatal("intervention changed reset selection")
	}
	stored, err := (persistence.Plans{DB: db}).Find(t.Context(), plan.ID)
	if err != nil || stored.Execution.Reset == nil || !reflect.DeepEqual(stored.Execution.Reset.ExpectedMount, grant.ExpectedMount) || stored.Execution.Reset.BindingSHA256 != grant.BindingSHA256 || !reflect.DeepEqual(stored.Execution.Reset.Public(), r) {
		t.Fatalf("invalid private snapshot: %v", err)
	}
	stored.Execution.Reset.ExpectedMount.RootUUID = "other"
	if changed, err := planner.ExecutionDigest(stored.Execution); err != nil || changed == plan.Digest {
		t.Fatalf("expected mount not covered by digest: %v", err)
	}
	stored.Execution.Reset.ExpectedMount.RootUUID = grant.ExpectedMount.RootUUID
	stored.Execution.Reset.BindingSHA256 = strings.Repeat("01", 32)
	if changed, err := planner.ExecutionDigest(stored.Execution); err != nil || changed == plan.Digest {
		t.Fatalf("binding not covered by digest: %v", err)
	}
	// Simulate a persisted plan admitted by an earlier controller. The public
	// intake gate cannot be the only protection against premature release.
	ctx := t.Context()
	runs := persistence.Runs{DB: db}
	_, err = runs.Accept(ctx, persistence.Admission{RunID: "reset-pending", Source: "api", RequestID: "reset-request",
		IdempotencyKey: plan.Generation + ":reset-pending", PlanGeneration: plan.Generation, AcceptedAt: time.Now(), ArtifactRetention: time.Hour,
		Submission: persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}})
	if err != nil {
		t.Fatal(err)
	}
	gate := &runtime.AdmissionGate{}
	restorer := runtime.TrafficRecovery{Store: runs, Plans: persistence.Plans{DB: db}}
	for range 2 {
		pending, err := gate.Refresh(ctx, runs)
		if err != nil || len(pending) != 1 {
			t.Fatalf("pending recovery count=%d err=%v", len(pending), err)
		}
		if err := restorer.Sweep(ctx, pending); !errors.Is(err, persistence.ErrResetPending) {
			t.Fatalf("reset recovery bypassed readiness check: %v", err)
		}
	}
	var isolated bool
	err = db.QueryRowContext(ctx, `SELECT finished_at IS NULL AND slot_released_at IS NULL AND outcome_event_seq IS NULL
		AND NOT EXISTS (SELECT 1 FROM evaluations WHERE run_id=r.run_id)
		AND NOT EXISTS (SELECT 1 FROM attempts WHERE run_id=r.run_id)
		FROM runs r WHERE run_id='reset-pending'`).Scan(&isolated)
	if err != nil || !isolated {
		t.Fatalf("recovery lost isolation or created an operation: %v", err)
	}
}

func TestRetiredResetPreview(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("retired route contacted") }))
	defer target.Close()
	for _, mode := range []string{"provider", "executor"} {
		t.Run(mode, func(t *testing.T) {
			settings, preview, params := loadFixture(t, target.URL)
			load := &preview.Load.Targets[0]
			load.ResetApproval = resetApproval()
			route := fixtureResetRoute(target.URL)
			if mode == "provider" {
				route.Provider.ID = "infra-machine-reset"
			} else {
				route.Executor.ID = "infra-http"
			}
			load.ResetApproval.Route = &route
			settings.PreviewBindingsPath = replayConfig(t, preview)
			h, db := replayService(t, settings)
			step := map[string]any{"id": "load", "target": "api", "capability": capability.HTTPLoadRef, "parameters": params, "inputs": map[string]any{"sample": map[string]any{"artifact": contract.Ref{ID: "dataset", Version: "v2"}}}}
			var scene struct{ Configuration struct{ Ref contract.Ref } }
			replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": "retired", "steps": []any{step}, "reset": resetSelection(*load)}, 201, &scene)
			var refusal struct{ Field string }
			replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 422, &refusal)
			var runs int
			proxyOK(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM runs").Scan(&runs))
			if refusal.Field != "reset" || runs != 0 {
				t.Fatalf("retired reset field=%q runs=%d", refusal.Field, runs)
			}
		})
	}
}
