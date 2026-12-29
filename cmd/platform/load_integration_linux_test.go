package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

// TestHTTPLoadPreview uses the production HTTP assembly with intake open.
// A valid preview must not accidentally reach an installed process or HTTP provider.
func TestHTTPLoadPreview(t *testing.T) {
	var calls atomic.Int32
	count := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(204) })
	target := httptest.NewServer(count)
	defer target.Close()
	settings, preview, params := loadFixture(t, target.URL)
	script := []byte("export default function(sample, send){send(sample)}")
	preview.Load.Targets[0].Script.SHA256 = fmt.Sprintf("%x", sha256.Sum256(script))
	good := preview.Load.Targets[0]
	settings.PreviewBindingsPath = replayConfig(t, preview)
	h, db := replayService(t, settings)
	files := map[string]any{}
	freeze := func(project, endpoint, version string, values map[string]any, wantField string) planner.PlanRef {
		t.Helper()
		step := map[string]any{"id": "load", "target": endpoint, "capability": capability.HTTPLoadRef, "parameters": values,
			"inputs": map[string]any{"sample": map[string]any{"artifact": contract.Ref{ID: "dataset", Version: version}}}}
		maps.Copy(step["inputs"].(map[string]any), files)
		var scene struct{ Configuration struct{ Ref contract.Ref } }
		replayCall(t, h, "scenarios", "", map[string]any{"project_id": project, "name": "bench", "steps": []any{step}}, 201, &scene)
		request := map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}
		if wantField != "" {
			var rejection struct {
				Code, Field string
				Step        string `json:"step_key"`
			}
			replayCall(t, h, "plans", "", request, 422, &rejection)
			if rejection.Code != "invalid_plan" || rejection.Step != "load" || rejection.Field != wantField {
				t.Fatalf("expected error on %s, got %+v", wantField, rejection)
			}
			return planner.PlanRef{}
		}
		var plan planner.PlanRef
		replayCall(t, h, "plans", "", request, 201, &plan)
		return plan
	}
	freeze("other", "api", "v2", params, "target")
	freeze("shop", "same", "v2", params, "target")
	freeze("shop", "api", "v1", params, "inputs.sample")
	for _, name := range []string{"stableMs", "includeTimeouts", "missingToleranceMs", "maxDroppedPerWindow", "maxAgeMs"} {
		p := maps.Clone(params)
		delete(p, name)
		freeze("shop", "api", "v2", p, "parameters."+name)
	}
	for name, n := range map[string]int{"stableMs": 5200, "windowMs": 0, "durationSeconds": 61, "maxVUs": 9, "iterationsPerSecond": 11, "stopErrorBps": 10001} {
		p := maps.Clone(params)
		p[name] = n
		freeze("shop", "api", "v2", p, "parameters."+name)
	}
	plan := freeze("shop", "api", "v2", params, "")
	var view json.RawMessage
	replayCall(t, h, "plans/"+plan.ID, "", nil, 200, &view)
	var read struct {
		Steps []struct {
			Resources planner.StepResources
			Location  planner.TargetIdentity `json:"execution_location"`
			Target    planner.TargetIdentity
		}
	}
	if err := json.Unmarshal(view, &read); err != nil || len(read.Steps) != 1 || strings.Contains(string(view), target.URL) || strings.Contains(string(view), good.Script.SHA256) {
		t.Fatalf("invalid public plan: %v", err)
	}
	s := read.Steps[0]
	if s.Target.ResourceID != "api" || s.Location.ResourceID != "generator" || s.Resources.Machine.ResourceID != "worker" || s.Resources.ResetScope.ResourceID != "disposable" ||
		s.Resources.ObservationSource.ResourceID != "events" || s.Resources.Tool.Version != preview.Load.ToolVersion || s.Resources.Script.Version != "v3" {
		t.Fatalf("lost frozen references: %+v", s)
	}
	stored, err := (persistence.Plans{DB: db}).Find(t.Context(), plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	op := stored.Execution.Steps[0]
	var intent capability.HTTPLoadIntent
	if json.Unmarshal(op.Intent, &intent) != nil || intent.Endpoint != good.URL || intent.SampleSHA256 != good.Sample.SHA256 || intent.Controls.StableMS != 5000 ||
		intent.Controls.IncludeTimeouts || op.Binding.ToolArtifactSHA256 != preview.Load.ToolSHA256 || op.Binding.SupportArtifactSHA256 != good.Script.SHA256 ||
		op.Inputs["sample"].Artifact.Version != "v2" || stored.Digest != plan.Digest {
		t.Fatal("lost pinned load contract")
	}
	checkPreviewRejections(t, h, db, plan, preview)
	var plans, runs int
	if err := db.QueryRowContext(t.Context(), "SELECT (SELECT count(*) FROM plans),(SELECT count(*) FROM runs)").Scan(&plans, &runs); err != nil || plans != 1 || runs != 0 || calls.Load() != 0 {
		t.Fatalf("plans=%d runs=%d external calls=%d err=%v", plans, runs, calls.Load(), err)
	}
	t.Run("latency_pair", func(t *testing.T) {
		checkLatencyPreview(t, h, persistence.Plans{DB: db}, params, preview)
		if err := db.QueryRow("SELECT count(*) FROM runs").Scan(&runs); err != nil || runs != 0 || calls.Load() != 0 {
			t.Fatalf("latency preview had side effects: runs=%d calls=%d err=%v", runs, calls.Load(), err)
		}
	})
	t.Run("project_files", func(t *testing.T) {
		files = uploadLoadFiles(t, h, db, script, params)
		changed := maps.Clone(params)
		changed["includeTimeouts"] = true
		freeze("shop", "api", "v2", changed, "inputs.template")
		pinned := freeze("shop", "api", "v2", params, "")
		snapshot, err := (persistence.Plans{DB: db}).Find(t.Context(), pinned.ID)
		var result capability.HTTPLoadIntent
		if err != nil || json.Unmarshal(snapshot.Execution.Steps[0].Intent, &result) != nil || result.Script != files["script"].(map[string]any)["artifact"] || result.Template != files["template"].(map[string]any)["artifact"] || calls.Load() != 0 {
			t.Fatalf("load lost file pins or started during preview: %v", err)
		}
	})
	t.Run("isolated_window_ledger", func(t *testing.T) {
		checkLoadJournal(t, persistence.Runs{DB: db}, stored)
	})
}

// Populate a distinct test Run at the persistence boundary. Public admission
// remains closed. No executable or external service is invoked in this fixture.
func checkLoadJournal(t *testing.T, store persistence.Runs, plan planner.Snapshot) {
	ctx := t.Context()
	start := time.Now().UTC().Truncate(time.Microsecond).Add(-10 * time.Second)
	now := start
	step := plan.Execution.Steps[0]
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := store.Accept(ctx, persistence.Admission{RunID: "journal", Source: "api", RequestID: "load-req",
		IdempotencyKey: plan.Generation + ":journal", PlanGeneration: plan.Generation, AcceptedAt: start, ArtifactRetention: time.Hour,
		Submission: persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}})
	must(err)
	deadline := start.Add(time.Minute)
	must(store.RecordStepWindow(ctx, "journal", step.ID, persistence.StepWindow{Eligible: start, Deadline: deadline}))
	binding, err := json.Marshal(step.Binding)
	must(err)
	op := contract.OperationIntent{RunID: "journal", StepKey: step.ID, AttemptID: "original", AttemptNo: 1, OperationID: "op",
		Action: contract.ActionStart, Provider: step.Binding.ProviderImplementation, Executor: step.Binding.ExecutorImplementation,
		Binding: binding, BindingDigest: step.Binding.ContractDigest, Payload: step.Intent, RecordedAt: start, Deadline: deadline}
	must(store.StoreIntent(ctx, op, nil))
	call := (contract.StartCall{RequestID: "start", Intent: op}).ExecutionCall()
	if err := store.ValidateStartDispatch(ctx, op, call); !errors.Is(err, persistence.ErrReceiptConflict) {
		t.Fatalf("launch without committed request: %v", err)
	}
	must(store.RecordCall(ctx, call))
	duplicate := call
	duplicate.RequestID = "another-start"
	if err := store.RecordCall(ctx, duplicate); !errors.Is(err, persistence.ErrCallAlreadyRecorded) {
		t.Fatalf("second native start for original attempt: %v", err)
	}
	must(store.ValidateStartDispatch(ctx, op, call))
	changed := call
	changed.Deadline = changed.Deadline.Add(-time.Second)
	if err := store.ValidateStartDispatch(ctx, op, changed); !errors.Is(err, persistence.ErrReceiptConflict) {
		t.Fatalf("changed launch deadline: %v", err)
	}
	fact := contract.ReceiptFact{Call: call, ResultID: "returned", Delivery: contract.Dispatched, StartHandle: "test", ObservedAt: start}
	if err := store.ConfirmReceipt(ctx, fact); !errors.Is(err, persistence.ErrReceiptMissing) {
		t.Fatalf("absent receipt: %v", err)
	}
	must(store.RecordReceipt(ctx, fact))
	must(store.ConfirmReceipt(ctx, fact))
	must(store.RecordReceipt(ctx, fact))
	changedFact := fact
	changedFact.StartHandle = "different"
	if err := store.ConfirmReceipt(ctx, changedFact); !errors.Is(err, persistence.ErrReceiptConflict) {
		t.Fatalf("changed handle: %v", err)
	}
	must(store.MarkTrafficStepStarted(ctx, op))
	t.Run("control_dispatch", func(t *testing.T) {
		checkControlDispatch(t, store, op)
	})
	_, source, err := capability.DecodeLoadStart(op)
	must(err)
	gate, err := runtime.NewStartGate(op.RunID, deadline, func() time.Time { return now })
	must(err)
	defer gate.Close()
	must(gate.BindLoad(op, "next", make(chan struct{})))
	w := contract.LoadObservation{Origin: source, Start: start, End: start.Add(time.Second), ReceivedAt: start.Add(time.Second), Starts: 5, Covered: true}
	wrong := w
	wrong.Origin.Source.Version = "other"
	if err := store.RecordLoadWindow(ctx, wrong); err == nil {
		t.Fatal("unregistered meter accepted")
	}
	for n := 1; n <= 6; n++ {
		now = w.End
		w.ReceivedAt = now
		w.Covered = n < 6
		ready, err := gate.CommitLoad(ctx, store, w)
		must(err)
		if ready != (n == 5) {
			t.Fatalf("window %d readiness=%v", n, ready)
		}
		must(store.RecordLoadWindow(ctx, w))
		w.Start = w.End
		w.End = w.End.Add(time.Second)
	}
	page, err := store.Timeline(ctx, op.RunID, 0, 100)
	must(err)
	count := 0
	for _, e := range page.Events {
		if e.Kind != "load_observation" {
			continue
		}
		count++
		if strings.Contains(string(e.Payload), source.Endpoint) || strings.Contains(string(e.Payload), "\"starts\"") != (count != 6) {
			t.Fatalf("misleading or private measurement: %s", e.Payload)
		}
	}
	if count != 6 {
		t.Fatalf("got %d load observations", count)
	}
}

func checkControlDispatch(t *testing.T, store persistence.Runs, op contract.OperationIntent) {
	ctx := t.Context()
	call := contract.ControlCall{RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, OperationID: op.OperationID,
		RequestID: "inspect-test", Action: contract.ActionInspect, Provider: op.Provider, Executor: op.Executor, BindingDigest: op.BindingDigest,
		Binding: op.Binding, Handle: "test", Deadline: op.Deadline.In(time.FixedZone("test", 3600))}
	reject := func(c contract.ControlCall) {
		t.Helper()
		if err := store.ValidateControlDispatch(ctx, c); !errors.Is(err, persistence.ErrReceiptConflict) {
			t.Fatalf("accepted unregistered or closed control %s: %v", c.RequestID, err)
		}
	}
	reject(call)
	if err := store.RecordCall(ctx, call.ExecutionCall()); err != nil {
		t.Fatal(err)
	}
	if err := store.ValidateControlDispatch(ctx, call); err != nil {
		t.Fatal(err)
	}
	// A stale digest must not conceal a changed registered action.
	setAction := func(action contract.Action) {
		t.Helper()
		_, err := store.DB.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{call,action}',to_jsonb($3::text))
        WHERE run_id=$1 AND internal_request_id=$2 AND kind='execution_call_recorded'`, call.RunID, call.RequestID, string(action))
		if err != nil {
			t.Fatal(err)
		}
	}
	setAction(contract.ActionStop)
	reject(call)
	setAction(call.Action)
	changed := call
	changed.Action = contract.ActionStop
	reject(changed)
	changed = call
	changed.RequestID = "other"
	reject(changed)
	changed = call
	changed.Executor.Version = "other"
	reject(changed)
	fact := contract.ReceiptFact{Call: call.ExecutionCall(), ResultID: "returned", ObservedAt: time.Now(), Delivery: contract.NotDispatched}
	if err := store.RecordReceipt(ctx, fact); err != nil {
		t.Fatal(err)
	}
	reject(call)
	setAction(contract.ActionStop)
	if err := store.ConfirmReceipt(ctx, fact); !errors.Is(err, persistence.ErrReceiptConflict) {
		t.Fatalf("corrupt original call: %v", err)
	}
	setAction(call.Action)
	if err := store.ConfirmReceipt(ctx, fact); err != nil {
		t.Fatal(err)
	}
}

func checkLatencyPreview(t *testing.T, h http.Handler, plans persistence.Plans, params map[string]any, preview config.PreviewSettings) planner.Snapshot {
	var ordered planner.Snapshot
	t.Helper()
	load := map[string]any{"id": "load", "target": "api", "capability": capability.HTTPLoadRef, "parameters": params,
		"inputs": map[string]any{"sample": map[string]any{"artifact": contract.Ref{ID: "dataset", Version: "v2"}}}}
	delay := map[string]any{"latencyMs": 100, "durationSeconds": 8, "recoveryMs": 3000}
	fault := map[string]any{"id": "delay", "target": "response-route", "capability": capability.NetworkLatencyRef, "parameters": delay}
	wantStep := "delay"
	freeze := func(gate string, order bool, overrides map[string]any, wantField string) planner.PlanRef {
		t.Helper()
		delete(fault, "dependencies")
		if gate != "" {
			fault["dependencies"] = []any{map[string]any{"step": "load", "gate": gate}}
		}
		steps := []any{load, fault}
		if !order {
			steps[0], steps[1] = steps[1], steps[0]
		}
		var scene struct{ Configuration struct{ Ref contract.Ref } }
		replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": "response latency", "steps": steps}, 201, &scene)
		request := map[string]any{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}
		maps.Copy(request, overrides)
		if wantField != "" {
			var rejection struct {
				Code, Field string
				Step        string `json:"step_key"`
			}
			replayCall(t, h, "plans", "", request, 422, &rejection)
			if rejection.Code != "invalid_plan" || rejection.Step != wantStep || rejection.Field != wantField {
				t.Fatalf("expected %s.%s got %+v", wantStep, wantField, rejection)
			}
			return planner.PlanRef{}
		}
		var plan planner.PlanRef
		replayCall(t, h, "plans", "", request, 201, &plan)
		return plan
	}
	for _, gate := range []string{"", "when_ready", "after_success", "after_terminal"} {
		freeze(gate, true, nil, "dependencies")
	}
	for name, value := range map[string]int{"latencyMs": 251, "durationSeconds": 11, "recoveryMs": 1500} {
		before := delay[name]
		delay[name] = value
		freeze("while_running", true, nil, "parameters."+name)
		delay[name] = before
	}
	freeze("while_running", true, map[string]any{"target_overrides": map[string]string{"load": "other-service"}}, "target")
	freeze("while_running", true, map[string]any{"parameter_overrides": map[string]any{"load": map[string]int{"durationSeconds": 17}}}, "parameters.recoveryMs")
	freeze("while_running", true, map[string]any{"parameter_overrides": map[string]any{"delay": map[string]int{"latencyMs": 251}}}, "parameters.latencyMs")
	wantStep = "load"
	short := maps.Clone(params)
	short["maxAgeMs"] = short["windowMs"]
	load["parameters"] = short
	freeze("while_running", true, nil, "parameters.maxAgeMs")
	load["parameters"] = params
	for _, order := range []bool{true, false} {
		ref := freeze("while_running", order, nil, "")
		snapshot, err := plans.Find(t.Context(), ref.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(snapshot.Execution.Steps) != 2 {
			t.Fatal("missing pressure or latency step")
		}
		intervention := snapshot.Execution.Steps[0]
		if order {
			ordered = snapshot
			intervention = snapshot.Execution.Steps[1]
		}
		var payload capability.LatencyIntent
		var cleanup capability.ProxyRoute
		if json.Unmarshal(intervention.Intent, &payload) != nil || json.Unmarshal(intervention.Cleanup, &cleanup) != nil ||
			payload.Route != cleanup || cleanup.ProxyName != "private-route" || cleanup.Instance.ID != "proxy-instance" ||
			cleanup.Direction != "downstream" || cleanup.ResetScope.ID != "disposable" || payload.ObservationSource.ID != "caller" ||
			payload.LoadStep != "load" || payload.LatencyMS != 100 || payload.RecoveryMS != 3000 || intervention.BudgetMS != 13000 ||
			intervention.Binding.RemoteIdentity == nil || intervention.Binding.RemoteIdentity.ResourceID != "proxy-instance" {
			t.Fatalf("invalid intervention %+v cleanup %+v", payload, cleanup)
		}
		var view json.RawMessage
		replayCall(t, h, "plans/"+ref.ID, "", nil, 200, &view)
		if strings.Contains(string(view), "private-route") || !strings.Contains(string(view), "proxy-instance") || !strings.Contains(string(view), "while_running") {
			t.Fatalf("incorrect public plan %s", view)
		}
		checkPreviewRejections(t, h, plans.DB, ref, preview)
	}
	return ordered
}

func loadFixture(t *testing.T, endpoint string) (config.DatabaseSettings, config.PreviewSettings, map[string]any) {
	t.Helper()
	settings := config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir()}
	preview := &config.PreviewSettings{}
	reg := func(id string) config.Registration {
		return config.Registration{Authority: "infra", ID: id, Revision: "r1"}
	}
	preview.Location = reg("generator")
	good := config.LoadTarget{Registration: reg("api"), ProjectID: "shop", Machine: reg("worker"), ResetScope: reg("disposable"),
		ObservationSource: reg("events"), Method: "POST", URL: endpoint + "/private",
		Script:                 config.LoadAsset{ID: "script", Version: "v3", SHA256: strings.Repeat("a", 64)},
		Sample:                 config.LoadAsset{ID: "dataset", Version: "v2", SHA256: strings.Repeat("b", 64)},
		MaxIterationsPerSecond: 10, MaxVUs: 8, MaxDurationSeconds: 60}
	same := good
	same.ID = "same"
	same.Machine = preview.Location
	same.Machine.Revision = "r2"
	preview.Load = &config.LoadSettings{ToolVersion: "v1.0.0", ToolSHA256: strings.Repeat("c", 64), Targets: []config.LoadTarget{good, same}}
	alternate := good
	alternate.Registration = reg("other-service")
	preview.Load.Targets = append(preview.Load.Targets, alternate)
	preview.LatencyTargets = []config.LatencyTarget{{Registration: reg("response-route"), ProjectID: "shop",
		Instance: reg("proxy-instance"), ProxyName: "private-route", Direction: "downstream", ToolVersion: "v2",
		LoadTarget: good.Registration, ResetScope: good.ResetScope, ObservationSource: reg("caller"),
		MaxLatencyMS: 250, MaxDurationSeconds: 10, ControlBudgetMS: 2000}}
	params := map[string]any{"iterationsPerSecond": 5, "maxVUs": 8, "durationSeconds": 60,
		"windowMs": 1000, "stableMs": 5000, "maxAgeMs": 1500, "missingToleranceMs": 0,
		"minStartsPerSecond": 4, "maxDroppedPerWindow": 0, "stopErrorBps": 500, "minSuccessBps": 9900, "maxP95Ms": 220, "includeTimeouts": false}
	return settings, *preview, params
}

func uploadLoadFiles(t *testing.T, h http.Handler, db *sql.DB, script []byte, params any) map[string]any {
	t.Helper()
	var js, template struct{ Ref contract.Ref }
	req := httptest.NewRequest(http.MethodPost, "/api/v3/project-scripts?project_id=shop", bytes.NewReader(script))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Sample-Name", "workload.js")
	req.Header.Set("Idempotency-Key", "workload-original")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &js) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	body, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	replayCall(t, h, "parameter-templates?project_id=shop", "load-template", body, 201, &template)
	for _, ref := range []contract.Ref{js.Ref, template.Ref} {
		item, err := (persistence.ArtifactIndex{DB: db}).Find(t.Context(), ref)
		if err != nil || !item.Retained || item.ExpiresAt != nil {
			t.Fatalf("temporary retention applied to reusable project file %v: %v", ref, err)
		}
	}
	files := map[string]any{}
	files["script"] = map[string]any{"artifact": js.Ref}
	files["template"] = map[string]any{"artifact": template.Ref}
	return files
}

func checkPreviewRejections(t *testing.T, h http.Handler, db *sql.DB, ref planner.PlanRef, preview config.PreviewSettings) {
	t.Helper()
	body := map[string]string{"plan_id": ref.ID, "plan_digest": ref.Digest}
	var problem struct{ Code string }
	replayCall(t, h, "runs", ref.Generation+":unconfigured-"+ref.ID, body, 503, &problem)
	if problem.Code != "run_execution_unconfigured" {
		t.Fatal(problem)
	}
	dir, policies, err := bootstrap.LoadExecutionCatalog()
	if err != nil {
		t.Fatal(err)
	}
	store := persistence.Runs{DB: db}
	gate := &runtime.AdmissionGate{}
	if _, err := gate.Refresh(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	checks := 0
	service := &runtime.TrafficRuntime{Generation: ref.Generation, Policies: policies, Parent: t.Context(), Gate: gate, Store: store, Plans: persistence.Plans{DB: db}, DeploymentPaused: func() (bool, error) { return false, nil },
		CheckPlan: func(ctx context.Context, s planner.Snapshot) error {
			checks++
			return bootstrap.ValidateTrafficPlan(ctx, dir, preview, persistence.ArtifactIndex{DB: db}, s)
		}}
	mux := http.NewServeMux()
	transport.RegisterRunSubmission(mux, service, false)
	replayCall(t, mux, "runs", ref.Generation+":blocked-"+ref.ID, body, 422, &problem)
	if problem.Code != "execution_binding_not_supported" || checks != 1 {
		t.Fatalf("rejection %v checks %d", problem, checks)
	}
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM runs WHERE plan_id=$1", ref.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("runs %d: %v", n, err)
	}
}
