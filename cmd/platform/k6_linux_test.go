package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

func TestLoadVersionConflict(t *testing.T) { testK6(t, "wrong_release") }

func checkLoadVersion(t *testing.T, handler http.Handler, run, expected string) {
	t.Helper()
	var snap struct {
		Version string `json:"event_stream_version"`
	}
	path := "runs/" + run
	replayCall(t, handler, path, "", nil, 200, &snap)
	var page struct {
		Events []struct {
			Tool     contract.Ref
			Software contract.ToolRelease
		}
	}
	replayCall(t, handler, path+"/events?after_seq=0&limit=500&event_stream_version="+snap.Version, "", nil, 200, &page)
	matches := 0
	for _, e := range page.Events {
		if e.Tool.ID != "k6" || e.Software == (contract.ToolRelease{}) {
			continue
		}
		matches++
		if e.Tool.Version != "v1" || e.Software.Expected != expected || e.Software.Observed != "v1.0.0" || e.Software.Source != "go_build_info" || len(e.Software.ArtifactSHA256) != 64 {
			t.Fatal("release record differs from verified binary", e)
		}
	}
	if matches != 1 {
		t.Fatal("expected one release observation", matches)
	}
}

func TestK6LiveProcess(t *testing.T) { testK6(t, "direct") }

func TestK6WorkloadDrift(t *testing.T) {
	// Admission must reject before execution. No k6 installation required.
	t.Setenv("PG_V3_TEST_K6", "/bin/true")
	for _, mode := range []string{"changed_docker", "changed_k8s"} {
		t.Run(mode, func(t *testing.T) { testK6(t, mode) })
	}
}

func TestK6IndependentCollection(t *testing.T) {
	for _, mode := range []string{"collect_ok", "collect_wrong", "collect_timeout"} {
		t.Run(mode, func(t *testing.T) { testK6(t, mode) })
	}
}

func TestK6Admission(t *testing.T) {
	for _, mode := range []string{"completed", "startup_no_k6", "startup_no_script", "startup_no_mapping", "restart_no_script", "missing_extension", "script_error", "remote_import", "missing_module", "preview_only", "missing_tool", "changed_tool", "project_files", "error_limit", "cancelled", "latency_pair", "wrong_sample_digest", "changed_endpoint", "changed_script_version", "changed_scope", "reset_required"} {
		t.Run(mode, func(t *testing.T) { testK6(t, mode) })
	}
}

func testK6(t *testing.T, mode string) {
	testK6WithProxy(t, mode, func(t *testing.T, endpoint string) config.ProxyControl {
		return isolatedProxyRoute(t, os.Getenv("PG_V3_TEST_TOXIPROXY"), endpoint)
	})
}
func testK6WithProxy(t *testing.T, mode string, proxyRoute func(*testing.T, string) config.ProxyControl) {
	binary, group := os.Getenv("PG_V3_TEST_K6"), os.Getenv("PG_V3_TEST_CGROUP")
	if binary == "" || group == "" {
		t.Skip("requires isolated k6 v1.0.0 and delegated cgroup")
	}
	tool, err := os.Open(binary)
	if err != nil {
		t.Fatal(err)
	}
	defer tool.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, tool); err != nil {
		t.Fatal(err)
	}
	var hits, other atomic.Int32
	paired := strings.HasPrefix(mode, "paired_")
	var injected atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/measured" {
			b, _ := io.ReadAll(r.Body)
			if string(b) == "payload" {
				hits.Add(1)
				if mode == "paired_caller" {
					_, _ = io.WriteString(w, "accepted:"+r.Header.Get("X-Item"))
					return
				}
				if mode == "paired_before" || mode == "paired_after" && injected.Load() {
					w.WriteHeader(409)
					return
				}
				if mode == "error_limit" {
					w.WriteHeader(503)
					return
				}
			}
		} else {
			other.Add(1)
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	script := []byte(`import http from 'k6/http';
 export default function(sample, send) {
 http.get(__ENV.PG_ENDPOINT + '/setup');
 send(sample);
 }`)
	switch mode {
	case "missing_extension", "docker_extension", "k8s_extension":
		script = []byte("import 'k6/x/missing_fixture';\n" + string(script))
	case "script_error":
		script = []byte("throw new Error('private script detail');\n" + string(script))
	case "remote_import":
		script = []byte("import '" + server.URL + "/dependency.js';\n" + string(script))
	case "missing_module":
		script = []byte("import './missing.js';\n" + string(script))
	}
	if paired {
		script = []byte(`import exec from 'k6/execution';
 export default function(sample,send){ if(send(sample).status===409) exec.test.abort("fixture load exit"); }`)
	}
	var checkCaller func(*sql.DB)
	if mode == "paired_caller" {
		script, checkCaller = pairedCallerScript(t)
	}
	if mode == "project_files" {
		script = []byte("const config=JSON.parse(open('./parameters.json')); if(config.iterationsPerSecond!==12) throw Error('wrong pinned template');\n" + string(script))
	}
	sample := []byte("payload")
	sha := func(body []byte) string { sum := sha256.Sum256(body); return hex.EncodeToString(sum[:]) }
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	settings := config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir()}
	_, db, err := configureService(ctx, settings, true)
	must(err)
	defer db.Close()
	local, err := artifact.OpenLocalStore(settings.ArtifactRoot)
	must(err)
	defer local.Close()
	index := persistence.ArtifactIndex{DB: db}
	publisher, err := artifact.NewPublisher(local, index)
	must(err)
	lifecycle, err := artifact.NewLifecycle(publisher, index)
	must(err)
	reg := func(key string) config.Registration {
		return config.Registration{ID: key, Revision: "r1", Authority: "infra"}
	}
	workspace := t.TempDir()
	must(os.Chmod(workspace, 0700))
	path := filepath.Join(t.TempDir(), "workload.js")
	must(os.WriteFile(path, script, 0600))
	if mode == "missing_tool" || mode == "changed_tool" {
		// Only mutate an isolated copy. Never touch the configured executable.
		data, err := os.ReadFile(binary)
		must(err)
		binary = filepath.Join(t.TempDir(), "k6")
		must(os.WriteFile(binary, data, 0700))
	}
	execution := &config.LoadExecutionSettings{Executable: binary, Workspace: workspace, CgroupRoot: group, Scripts: map[string]string{sha(script): path}}
	if mode == "missing_docker_image" || mode == "missing_k8s_image" || mode == "missing_namespace" || mode == "docker_extension" || mode == "k8s_extension" {
		execution.Workload = workloadErrorEngine(t, mode)
	}
	settings.PreviewBindingsPath = replayConfig(t, config.PreviewSettings{Location: reg("generator"), Load: &config.LoadSettings{
		Execution: execution, ToolVersion: "v1.0.0", ToolSHA256: hex.EncodeToString(hash.Sum(nil)), Targets: []config.LoadTarget{},
	}})
	rec := uploadK6Sample(t, settings, sample)
	if rec.SHA256 != sha(sample) {
		t.Fatal("dataset changed during upload")
	}
	if mode == "direct" {
		execution = nil
	}
	sampleDigest := rec.SHA256
	if mode == "wrong_sample_digest" {
		sampleDigest = sha([]byte("different"))
	}
	var routes []config.LatencyTarget
	endpoint := server.URL
	seconds := int64(4)
	intervention := 1
	if mode == "latency_pair" || paired {
		routes = []config.LatencyTarget{{Registration: reg("response"), ProjectID: "shop", Instance: reg("proxy"), ProxyName: "test-route",
			Direction: "downstream", ToolVersion: "v2", LoadTarget: reg("api"), ResetScope: reg("reset"), ObservationSource: reg("caller"),
			MaxLatencyMS: 50, MaxDurationSeconds: 1, ControlBudgetMS: 500}}
		if paired {
			route := proxyRoute(t, server.URL)
			endpoint = "http://" + route.Listen
			routes[0].Control = &route
			routes[0].ProxyName = "private-route"
			routes[0].ToolVersion = "2.13.0"
			routes[0].MaxDurationSeconds = 3
			routes[0].ControlBudgetMS = 2000
			seconds = 8
			if mode == "paired_missing_window" {
				// This test needs a completed recovery window before it can
				// remove evidence. Allow extra load time for the control calls.
				seconds = 10
			}
			intervention = 3
		}
	}
	settings.PreviewBindingsPath = replayConfig(t, config.PreviewSettings{Location: reg("generator"), LatencyTargets: routes, Load: &config.LoadSettings{Execution: execution, ToolVersion: "v1.0.0", ToolSHA256: hex.EncodeToString(hash.Sum(nil)),
		Targets: []config.LoadTarget{{Registration: reg("api"), Machine: reg("fixture"), ResetScope: reg("reset"), ObservationSource: reg("meter"), ProjectID: "shop",
			URL: endpoint + "/measured", Method: "POST", Script: config.LoadAsset{ID: "project-script", Version: "v1", SHA256: sha(script)},
			Sample: config.LoadAsset{ID: rec.Ref.ID, Version: rec.Ref.Version, SHA256: sampleDigest}, MaxIterationsPerSecond: 12, MaxVUs: 2, MaxDurationSeconds: seconds}}}})
	controls := capability.LoadControls{WindowMS: 500, StableMS: 1000, MaxAgeMS: 2000, MinStartsPerSecond: 8, MaxVUs: 2, DurationSeconds: 4, IterationsPerSecond: 12, MaxP95MS: 1000, MinSuccessBPS: 9000, StopErrorBPS: 1000}
	if mode == "project_copy" {
		checkLoadProjectCopy(t, settings, rec, controls, &hits, &other)
		return
	}
	if mode == "wrong_release" {
		preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
		must(err)
		preview.Load.ToolVersion = "v9.9.9"
		settings.PreviewBindingsPath = replayConfig(t, *preview)
	}
	var readCount atomic.Int32
	if strings.HasPrefix(mode, "collect_") || strings.HasPrefix(mode, "paired_counter") {
		preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
		must(err)
		counter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/v1/request-count" {
				w.WriteHeader(404)
				return
			}
			readCount.Add(1)
			if mode == "collect_timeout" {
				<-r.Context().Done()
				return
			}
			q := r.URL.Query()
			original := q.Get("observed_operation_id")
			if mode == "collect_wrong" || mode == "paired_counter_wrong" {
				original = "foreign-task"
			}
			count := 0
			if mode == "paired_counter" {
				count = 6
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"source_id": "independent", "source_version": "v1", "scope": "requests", "run_id": q.Get("run_id"), "step_key": q.Get("step_key"), "attempt_id": q.Get("attempt_id"), "observed_operation_id": original, "window_start": q.Get("window_start"), "window_end": q.Get("window_end"), "request_count": count}); err != nil {
				t.Error(err)
			}
		}))
		defer counter.Close()
		preview.Load.Targets[0].Reader = &config.ObservationReader{Source: contract.Ref{ID: "independent", Version: "v1"}, Scope: "requests", Origin: counter.URL, BudgetMS: 220}
		settings.PreviewBindingsPath = replayConfig(t, preview)
	}
	draft := map[string]any{"project_id": "shop", "name": "k6 isolated"}
	var endpointReset *resetEndpoint
	if strings.HasPrefix(mode, "reset_handoff") {
		endpointReset = newResetEndpoint(t, db, mode)
	}
	var independent *independentResetService
	if strings.HasPrefix(mode, "independent_") {
		independent = newIndependentReset(t, mode)
	}
	if independent != nil || mode == "reset_required" || mode == "reset_reservation" || endpointReset != nil {
		preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
		must(err)
		target := &preview.Load.Targets[0]
		target.ResetApproval = resetApproval()
		if independent != nil {
			target.ResetApproval.Route = &independent.route
			target.ResetApproval.ExpectedMount = &contract.ResetBaseline{RootUUID: "original", MountStatus: "root_lvm"}
		}
		if endpointReset != nil && endpointReset.release != "" {
			target.ResetApproval.ExpectedMount = &contract.ResetBaseline{RootUUID: "root", MountStatus: "root_lvm"}
			if endpointReset.release == "wrong_volume" {
				target.ResetApproval.ExpectedMount.RootUUID = "other"
			}
			if endpointReset.release == "wrong_class" {
				target.ResetApproval.ExpectedMount.MountStatus = "separate_lvm"
			}
		}
		if endpointReset != nil {
			route := fixtureResetRoute(endpointReset.origin)
			target.ResetApproval.Route = &route
		}
		if mode == "reset_reservation" {
			target.ResetApproval.Route = &contract.ResetRoute{Provider: contract.Ref{ID: "test-infra", Version: "v1"}, Executor: contract.Ref{ID: "test-http", Version: "v1"}}
		}
		draft["reset"] = resetSelection(*target)
		settings.PreviewBindingsPath = replayConfig(t, preview)
	}
	switch mode {
	case "startup_no_script":
		must(os.Remove(path))
	case "startup_no_k6", "startup_no_mapping":
		binding, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
		must(err)
		if mode == "startup_no_k6" {
			binding.Load.Execution.Executable = filepath.Join(workspace, "absent")
		} else {
			binding.Load.Execution.Scripts = nil
		}
		settings.PreviewBindingsPath = replayConfig(t, binding)
	}
	prepared := mode == "paired_prepared" || mode == "paired_prepare_failed"
	var prepCalls admissionCalls
	if prepared {
		phase := "OK"
		if mode == "paired_prepare_failed" {
			phase = "FAIL"
		}
		binding, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
		must(err)
		binding.HTTPTasks = []config.HTTPTask{admissionTask(t, &prepCalls, phase)}
		settings.PreviewBindingsPath = replayConfig(t, *binding)
	}
	executionPath := settings.PreviewBindingsPath
	if mode == "preview_only" {
		restricted, err := config.ReadPreviewSettings(executionPath)
		must(err)
		restricted.Load.Execution = nil
		settings.PreviewBindingsPath = replayConfig(t, restricted)
	}
	handler, serviceDB, err := configureService(ctx, settings, false)
	must(err)
	defer serviceDB.Close()
	service, _ := handler.(*serviceWithShutdown)
	defer func() {
		if service != nil {
			service.Shutdown()
		}
	}()
	step := map[string]any{"id": "load", "target": "api", "capability": capability.HTTPLoadRef, "parameters": controls,
		"inputs": map[string]any{"sample": map[string]any{"artifact": rec.Ref}}}
	if mode == "project_files" {
		for k, v := range uploadLoadFiles(t, handler, db, script, controls) {
			step["inputs"].(map[string]any)[k] = v
		}
	}
	steps := []any{step}
	if paired {
		controls.DurationSeconds = seconds
		controls.MaxAgeMS = 1200
		step["parameters"] = controls
	}
	if mode == "latency_pair" || paired {
		steps = append(steps, map[string]any{"id": "delay", "target": "response", "capability": capability.NetworkLatencyRef,
			"parameters":   map[string]int{"durationSeconds": intervention, "latencyMs": 25, "recoveryMs": 500},
			"dependencies": []any{map[string]string{"step": "load", "gate": "while_running"}}})
	}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	if prepared {
		step["dependencies"] = []any{map[string]string{"step": "prepare", "gate": "after_success"}}
		// Keep the submitted list in reverse order to exercise dependency resolution.
		steps = []any{steps[1], step, map[string]any{"id": "prepare", "target": "fixture", "capability": capability.HTTPTaskRef, "parameters": map[string]int{"timeoutSeconds": 5}}}
	}
	draft["steps"] = steps
	replayCall(t, handler, "scenarios", "", draft, 201, &scene)
	if strings.HasPrefix(mode, "startup_no_") || mode == "remote_import" || mode == "missing_module" {
		field, reason := "inputs.script", "load_script_unavailable"
		if mode == "startup_no_k6" {
			field, reason = "provider", "load_tool_unavailable"
		}
		var item struct {
			Unavailable bool
			Reason      string `json:"unavailable_reason"`
		}
		replayCall(t, handler, "capabilities/load.http/versions/v1", "", nil, 200, &item)
		if !item.Unavailable || item.Reason != reason {
			t.Fatalf("wrong load availability: %+v", item)
		}
		var problem json.RawMessage
		replayCall(t, handler, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 422, &problem)
		if !strings.Contains(string(problem), field) || hits.Load() != 0 || other.Load() != 0 {
			t.Fatalf("expected local rejection, got %s", problem)
		}
		return
	}
	var plan planner.PlanRef
	previewHandler := handler
	previewRequest := map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}
	if mode == "wrong_sample_digest" {
		var rejection struct{ Code, Field string }
		replayCall(t, handler, "plans", "", previewRequest, 422, &rejection)
		if rejection.Code != "invalid_plan" || rejection.Field != "inputs.sample" || hits.Load()+other.Load() != 0 {
			t.Fatalf("wrong sample digest: %+v", rejection)
		}
		return
	}
	if independent != nil {
		independent.run(t, handler, db, previewRequest, &hits, settings, &service)
		return
	}
	if draft["reset"] != nil {
		var refusal struct{ Field string }
		replayCall(t, handler, "plans", "", previewRequest, 422, &refusal)
		if refusal.Field != "reset" || hits.Load()+other.Load() != 0 {
			t.Fatalf("reset preview: %+v hits=%d other=%d", refusal, hits.Load(), other.Load())
		}
		previewHandler = archivedResetPreview(t, settings, db)
	}
	replayCall(t, previewHandler, "plans", "", previewRequest, 201, &plan)
	if mode == "restart_no_script" {
		service.Shutdown()
		service = nil
		serviceDB.Close()
		must(os.Remove(path))
		active, _ := replayService(t, settings)
		var refusal struct{ Code string }
		replayCall(t, active, "runs", "test:frozen", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 422, &refusal)
		var count int
		must(db.QueryRowContext(ctx, "SELECT count(*) FROM runs").Scan(&count))
		if refusal.Code != "execution_binding_not_supported" || count != 0 || hits.Load()+other.Load() != 0 {
			t.Fatalf("disabled script admitted after restart: %+v runs=%d", refusal, count)
		}
		return
	}
	if strings.HasSuffix(mode, "_extension") || mode == "script_error" {
		want := "script_exception"
		if strings.HasSuffix(mode, "_extension") {
			want = "tool_dependency_unavailable"
		}
		checkScriptFailure(t, handler, db, plan, want)
		if hits.Load()+other.Load() != 0 {
			t.Fatal("dependency failure sent workload traffic")
		}
		return
	}
	if mode == "wrong_release" || mode == "missing_tool" || mode == "changed_tool" || execution != nil && execution.Workload != nil {
		want := "tool_unavailable"
		if execution.Workload != nil {
			want = "image_unavailable"
			if mode == "missing_namespace" {
				want = "namespace_unavailable"
			}
		} else if mode == "wrong_release" {
			want = "tool_mismatch"
		} else if mode == "missing_tool" {
			must(os.Remove(binary))
		} else {
			must(os.WriteFile(binary, []byte("replaced"), 0700))
			want = "tool_mismatch"
		}
		body := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
		var accepted struct {
			ID string `json:"run_id"`
		}
		replayCall(t, handler, "runs", "test:k6", body, 202, &accepted)
		var status, reason string
		for until := time.Now().Add(10 * time.Second); time.Now().Before(until); {
			must(db.QueryRowContext(ctx, "SELECT status,coalesce(error_code,'') FROM step_runs WHERE run_id=$1", accepted.ID).Scan(&status, &reason))
			if status == "failed" {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if execution.Workload != nil {
			attempts, err := (persistence.Runs{DB: db}).RecoveryAttempts(ctx, accepted.ID)
			must(err)
			if len(attempts) != 1 || attempts[0].IdentityConflict {
				t.Fatal("missing or conflicting original attempt")
			}
			a := attempts[0]
			if mode == "missing_k8s_image" {
				if a.Handle == "" || a.NotDispatched || !a.Reclaimed || a.ToolFailure != contract.MissingImage {
					t.Fatal("lost accepted job or cleanup evidence")
				}
			} else if !a.NotDispatched || a.Handle != "" || a.StartErrorCode != want {
				t.Fatal("lost confirmed rejection")
			}
		}
		if mode == "wrong_release" {
			checkLoadVersion(t, handler, accepted.ID, "v9.9.9")
		}
		if status != "failed" || reason != want || hits.Load() != 0 || other.Load() != 0 {
			t.Fatalf("lost tool failure: status=%s reason=%s hits=%d other=%d", status, reason, hits.Load(), other.Load())
		}
		return
	}
	if mode == "preview_only" {
		if service != nil {
			service.Shutdown()
			service = nil
		}
		serviceDB.Close()
		settings.PreviewBindingsPath = executionPath
		active, _ := replayService(t, settings)
		t.Run("concurrent_denial", func(t *testing.T) {
			for _, key := range []string{"test:old", "test:old", "test:another"} {
				t.Run(key, func(t *testing.T) {
					t.Parallel()
					var refusal struct{ Code, Field string }
					replayCall(t, active, "runs", key, map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 422, &refusal)
					if refusal.Code != "execution_binding_not_supported" || refusal.Field != "eligibility" {
						t.Fatalf("unexpected refusal: %+v", refusal)
					}
				})
			}
		})
		var count int
		must(db.QueryRowContext(ctx, "SELECT count(*) FROM runs").Scan(&count))
		if count != 0 || hits.Load() != 0 {
			t.Fatal("old preview entered execution")
		}
		var old, fresh struct {
			planner.PlanRef
			Eligibility string
		}
		replayCall(t, active, "plans/"+plan.ID, "", nil, 200, &old)
		replayCall(t, active, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &fresh)
		if old.Eligibility != "preview_only" || fresh.Eligibility != "executable" || old.Digest != plan.Digest || fresh.Digest == plan.Digest {
			t.Fatalf("old=%+v fresh=%+v", old, fresh)
		}
		verifyK6Admission(t, active, db, fresh.PlanRef, "completed", &hits, &other)
		return
	}
	if mode == "reset_reservation" || endpointReset != nil {
		replayCall(t, handler, "runs", "test:unsigned", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 422, nil)
		service.Shutdown()
		service = nil
		verifyResetReservation(t, settings, db, plan, &hits, endpointReset)
		return
	}
	if mode == "reset_required" {
		replayCall(t, handler, "runs", "test:reset", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 422, nil)
		var count int
		must(db.QueryRowContext(ctx, "SELECT count(*) FROM runs").Scan(&count))
		if count != 0 || hits.Load() != 0 || other.Load() != 0 {
			t.Fatal("reset-required plan degraded into load-only execution")
		}
		return
	}
	if strings.HasPrefix(mode, "changed_") {
		service.Shutdown()
		service = nil
		preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
		must(err)
		target := &preview.Load.Targets[0]
		switch mode {
		case "changed_docker", "changed_k8s":
			w := &contract.WorkloadTarget{Mode: strings.TrimPrefix(mode, "changed_"), Socket: "/run/fixture.sock", Image: "tool@sha256:" + strings.Repeat("a", 64)}
			if w.Mode == "k8s" {
				w.Namespace, w.Node = "test", "worker"
			}
			preview.Load.Execution.Workload = w
		case "changed_endpoint":
			target.URL += "/changed"
		case "changed_script_version":
			target.Script.Version = "v2"
		case "changed_scope":
			target.ResetScope.Revision = "r2"
		}
		settings.PreviewBindingsPath = replayConfig(t, preview)
		handler, _ = replayService(t, settings)
	}
	if paired {
		if mode == "paired_prepared" {
			// Reload the frozen graph in a new service before admission.
			service.Shutdown()
			service = nil
			serviceDB.Close()
			handler, _ = replayService(t, settings)
		}
		if mode == "paired_normal" || prepared {
			body := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
			var accepted, repeated struct {
				ID string `json:"run_id"`
			}
			replayCall(t, handler, "runs", "test:pair", body, 202, &accepted)
			replayCall(t, handler, "runs", "test:pair", body, 202, &repeated)
			if accepted.ID == "" || repeated != accepted {
				t.Fatal("duplicate pair submission")
			}
			result := awaitReplay(t, handler, accepted.ID)
			if prepared {
				if prepCalls.starts.Load() != 1 {
					t.Fatalf("expected one preparation, got %d", prepCalls.starts.Load())
				}
				if mode == "paired_prepare_failed" {
					var calls int
					must(db.QueryRowContext(ctx, "SELECT count(*) FROM run_events WHERE run_id=$1 AND step_key IN ('load','delay') AND kind='execution_call_recorded'", accepted.ID).Scan(&calls))
					if calls != 0 || hits.Load() != 0 || result.RunStatus != "failed" {
						t.Fatalf("failed prerequisite: status=%s calls=%d hits=%d", result.RunStatus, calls, hits.Load())
					}
					return
				}
				var ordered bool
				must(db.QueryRowContext(ctx, `SELECT
					max(seq) FILTER (WHERE kind='step_finished' AND step_key='prepare') <
					min(seq) FILTER (WHERE kind='start_intent_recorded' AND step_key='load')
					FROM run_events WHERE run_id=$1`, accepted.ID).Scan(&ordered))
				if !ordered || result.RunStatus != "completed" {
					t.Fatalf("preparation before load=%t status=%s", ordered, result.RunStatus)
				}
			}
			checkInterventionEvents(t, ctx, db, accepted.ID, "paired_normal")
			return
		}
		service.Shutdown()
		service = nil
		checkMode := mode
		if checkCaller != nil {
			checkMode = "paired_normal"
		}
		observed := strings.HasPrefix(mode, "paired_counter")
		if observed {
			if mode != "paired_counter" {
				checkMode = "paired_before"
			} else {
				checkMode = "paired_normal"
			}
		}
		checkLoadIntervention(t, settings, db, plan, checkMode, &injected)
		if checkCaller != nil {
			checkCaller(db)
		}
		if observed {
			var completed, windows int
			must(db.QueryRowContext(ctx, "SELECT count(*) FILTER(WHERE kind='collect_result'),count(*) FILTER(WHERE kind='load_observation') FROM run_events").Scan(&completed, &windows))
			if completed == 0 || completed != windows || completed != int(readCount.Load()) {
				t.Fatalf("reads=%d results=%d windows=%d", readCount.Load(), completed, windows)
			}
		}
		return
	}
	if mode == "summary_restart" || mode == "unpublished_restart" {
		service.Shutdown()
		service = nil
		verifySummaryRestart(t, settings, db, plan, &hits, mode == "unpublished_restart")
		return
	}
	if mode != "direct" {
		if strings.HasPrefix(mode, "collect_") {
			want := "collect_ok"
			if mode != "collect_ok" {
				want = "observation_failed"
			}
			verifyK6Admission(t, handler, db, plan, want, &hits, &other)
			var requests, dispatched, results, valid, gaps int
			must(db.QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE kind='collect_requested'),count(*) FILTER(WHERE kind='collect_dispatched'),count(*) FILTER(WHERE kind='collect_result'),count(*) FILTER(WHERE kind='collect_result' AND payload#>>'{observation,request_count}'='0'),count(*) FILTER(WHERE kind='collect_result' AND payload->>'gap'=$1) FROM run_events`, map[string]string{"collect_wrong": "observation_identity_mismatch", "collect_timeout": "observation_timeout_or_cancelled"}[mode]).Scan(&requests, &dispatched, &results, &valid, &gaps))
			if requests == 0 || requests != dispatched || requests != results || requests != int(readCount.Load()) || mode == "collect_ok" && valid != results || mode != "collect_ok" && (gaps != 1 || valid != 0 || requests != 1) {
				t.Fatalf("observations requested=%d dispatched=%d results=%d valid=%d gaps=%d reads=%d", requests, dispatched, results, valid, gaps, readCount.Load())
			}
			var id string
			must(db.QueryRowContext(ctx, "SELECT run_id FROM runs").Scan(&id))
			var snap struct {
				Version string `json:"event_stream_version"`
			}
			path := "runs/" + id
			replayCall(t, handler, path, "", nil, 200, &snap)
			var page struct {
				Events []struct {
					Kind        string
					Independent map[string]any
					Missing     map[string]any `json:"missing_window"`
					Error       string         `json:"error_code"`
				}
			}
			replayCall(t, handler, path+"/events?after_seq=0&limit=500&event_stream_version="+snap.Version, "", nil, 200, &page)
			for _, e := range page.Events {
				if e.Kind != "collect_result" {
					continue
				}
				results--
				if mode == "collect_ok" {
					if len(e.Independent) != 5 || e.Independent["request_count"] != float64(0) || e.Error != "" {
						t.Fatal(e)
					}
				} else if e.Independent != nil || e.Error == "" || len(e.Missing) != 4 || e.Missing["source_id"] != "independent" {
					t.Fatal(e)
				}
			}
			if results != 0 {
				t.Fatal("missing collection events")
			}
			if mode == "collect_ok" {
				checkLateLoadWindow(t, handler, db, id, snap.Version)
				if int(readCount.Load()) != requests {
					t.Fatal("historical sample triggered live collection")
				}
			}
			if mode == "collect_wrong" {
				// Simulate a restart with a committed dispatch but no final receipt in this isolated fixture.
				_, closeErr := db.ExecContext(ctx, "DELETE FROM run_events WHERE run_id=$1 AND kind='collect_result'", id)
				must(closeErr)
				store := persistence.Runs{DB: db}
				must(store.CloseInterruptedCollections(ctx, id))
				must(store.CloseInterruptedCollections(ctx, id))
				var n int
				must(db.QueryRowContext(ctx, `SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='collect_result' AND payload->>'gap'='observation_interrupted' AND payload#>>'{missing_window,source_id}'='independent'`, id).Scan(&n))
				if n != 1 || readCount.Load() != 1 {
					t.Fatalf("recovered windows=%d reads=%d", n, readCount.Load())
				}
			}
			return
		}
		if mode == "project_files" {
			verifyK6Admission(t, handler, db, plan, "completed", &hits, &other)
			var count int
			must(db.QueryRowContext(ctx, "SELECT count(DISTINCT input_slot) FROM artifact_uses WHERE released_at IS NOT NULL AND input_slot IN ('sample','script','template')").Scan(&count))
			if count != 3 {
				t.Fatalf("released %d of 3 load inputs", count)
			}
			return
		}
		verifyK6Admission(t, handler, db, plan, mode, &hits, &other)
		return
	}
	saved, err := (persistence.Plans{DB: db}).Find(ctx, plan.ID)
	must(err)
	frozen := saved.Execution.Steps[0]
	b := frozen.Binding
	binding, err := json.Marshal(b)
	must(err)
	ledger := persistence.Runs{DB: db}
	// The test admits a fixture directly. This deployment has no execution opt-in.
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, err = ledger.Accept(ctx, persistence.Admission{RunID: "run", Source: "api", RequestID: "request", IdempotencyKey: "test:isolated",
		PlanGeneration: plan.Generation, AcceptedAt: now, ArtifactRetention: time.Hour, Submission: persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}})
	must(err)
	deadline := now.Add(time.Duration(frozen.BudgetMS) * time.Millisecond)
	must(ledger.RecordStepWindow(ctx, "run", "load", persistence.StepWindow{Eligible: now, Deadline: deadline}))
	op := contract.OperationIntent{RunID: "run", StepKey: "load", AttemptID: "attempt", AttemptNo: 1, OperationID: "original", Action: contract.ActionStart,
		Provider: b.ProviderImplementation, Executor: b.ExecutorImplementation, Binding: binding, BindingDigest: b.ContractDigest, Payload: frozen.Intent, RecordedAt: now, Deadline: deadline}
	handoff, err := runtime.PrepareIntent(ctx, lifecycle, ledger, op, map[string]contract.Ref{"sample": rec.Ref})
	must(err)
	must(handoff.Persist(ctx))
	confirmed, err := handoff.Confirm(ctx)
	must(err)
	assets := provider.K6Assets{Executable: binary, Version: frozen.Resources.Tool.Version, MaxExecutableBytes: 160 << 20, MaxLogBytes: 4096, Script: script, Artifacts: lifecycle, Uses: index, MaxSampleBytes: 1024}
	for _, field := range []string{"script", "version"} {
		changed := assets
		switch field {

		case "script":
			changed.Script = []byte("changed")
		case "version":
			changed.Version = "new"
		}
		if _, _, err := provider.NewK6Strategy(op, changed); err == nil {
			t.Fatalf("accepted drift of %s", field)
		}
	}
	strategy, stream, err := provider.NewK6Strategy(op, assets)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	if err = os.Chmod(work, 0700); err != nil {
		t.Fatal(err)
	}
	processes, err := executor.NewLocalProcesses(pool, work, group, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	native, err := provider.NewProcess(processes, strategy)
	if err != nil {
		t.Fatal(err)
	}
	router, err := dispatch.New(map[dispatch.Binding]dispatch.ProviderBinding{
		{Provider: op.Provider, Executor: op.Executor, Digest: op.BindingDigest}: {Start: native, Control: native},
	}, ledger.ValidateStartDispatch, ledger.ValidateControlDispatch)
	if err != nil {
		t.Fatal(err)
	}
	g, err := runtime.NewStartGate(op.RunID, deadline, nil)
	must(err)
	defer g.Close()
	if err = g.BindLoad(op, "intervene", stream.Done()); err != nil {
		t.Fatal(err)
	}
	call, err := g.Authorize(confirmed, "load-start", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := (runtime.RecordedDispatch{Ledger: ledger, Router: router}).Start(ctx, call)
	if err != nil || !receipt.Stored || receipt.Fact.Delivery != contract.Dispatched {
		t.Fatalf("start failed: %+v %v", receipt, err)
	}
	ref := executor.ProcessRef{RunID: op.RunID, AttemptID: op.AttemptID, OperationID: op.OperationID, Handle: receipt.Fact.StartHandle}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _ = processes.Stop(ctx, ref)
		if err := processes.ReleaseOutputs(ref); err != nil {
			t.Error(err)
		}
	})
	must(ledger.MarkTrafficStepStarted(ctx, op))
	ready := false
	var windows, starts, gaps int64
	for {
		select {
		case w := <-stream.Windows():
			windows++
			if !w.Covered {
				gaps++
			}
			starts += w.Starts
			eligible, err := g.CommitLoad(ctx, ledger, w)
			must(err)
			if eligible && !ready {
				if windows < 2 {
					t.Fatal("early readiness")
				}
				ready = true
			}
		case <-stream.Done():
			goto ended
		case <-time.After(time.Until(deadline)):
			t.Fatal("no k6 exit")
		}
	}
ended:
	_, stderr, _, _ := processes.RawLogs(ref)
	if stream.Err() != nil || !ready || starts > int64(hits.Load()) || hits.Load() == 0 || other.Load() == 0 {
		t.Fatalf("windows=%d starts=%d target=%d setup=%d err=%v stderr=%.500s", windows, starts, hits.Load(), other.Load(), stream.Err(), stderr)
	}
	page, err := ledger.Timeline(ctx, op.RunID, 0, 100)
	must(err)
	var savedWindows int64
	for _, e := range page.Events {
		if e.Kind == "load_observation" {
			savedWindows++
		}
	}
	if savedWindows != windows {
		t.Fatalf("missing observations %d/%d", savedWindows, windows)
	}
	for {
		state, err := processes.Inspect(ref)
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("reap: %+v %v", state, err)
		}
		if state.Reaped {
			if state.ExitCode != 0 {
				t.Fatalf("k6 exit %d: %.500s", state.ExitCode, stderr)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	checked, err := (runtime.RecordedDispatch{Ledger: ledger, Router: router}).Control(ctx, contract.ControlCall{
		RequestID: "inspect", RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, OperationID: op.OperationID, Action: contract.ActionInspect,
		Provider: op.Provider, Executor: op.Executor, BindingDigest: op.BindingDigest, Binding: op.Binding, Handle: ref.Handle, Deadline: deadline})
	must(err)
	if !checked.Stored || checked.Fact.Snapshot == nil || !checked.Fact.Snapshot.Reclaimed {
		t.Fatal("unverified k6 exit")
	}
	output, summary, err := (provider.K6Collector{Executor: processes, Artifacts: publisher}).Collect(ctx, op, ref)
	must(err)
	if summary.Starts == nil || *summary.Starts != int64(hits.Load()) || summary.P95MS == nil || !output.Ref.Valid() {
		t.Fatalf("summary mismatch hits=%d summary=%+v", hits.Load(), summary)
	}
	completion := persistence.TrafficCompletion{RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, Slot: "summary", Output: output.Ref, FinishedAt: time.Now().UTC()}
	if err := ledger.CompleteTrafficStep(ctx, completion); !errors.Is(err, persistence.ErrReceiptConflict) {
		t.Fatalf("unverified summary bypassed publication receipt: %v", err)
	}
	body, err := lifecycle.OpenPublished(ctx, output)
	must(err)
	_, err = provider.ReadK6Summary(body, op)
	must(err)
	must(ledger.RecordLoadPublication(ctx, op, output))
	must(body.Close())
	completion.FinishedAt = time.Now().UTC()
	must(ledger.CompleteTrafficStep(ctx, completion))
	var active int
	must(db.QueryRowContext(ctx, "SELECT count(*) FROM artifact_uses WHERE run_id=$1 AND released_at IS NULL", op.RunID).Scan(&active))
	if active != 0 {
		t.Fatal("load sample still in use")
	}
	t.Logf("%d closed windows (%d gaps), %d starts in closed windows, %d measured requests, %d auxiliary requests", windows, gaps, starts, hits.Load(), other.Load())
}

type k6Sample struct {
	Ref, Kind contract.Ref
	SHA256    string
}

// Import before registering the target, then restart with the immutable reference.
func uploadK6Sample(t *testing.T, settings config.DatabaseSettings, body []byte) k6Sample {
	t.Helper()
	h, db, err := configureService(t.Context(), settings, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer h.(*serviceWithShutdown).Shutdown()
	const path = "load-datasets?project_id=shop"
	var rec, repeat k6Sample
	replayCall(t, h, path, "load-invalid", []byte{0xff}, 422, nil)
	replayCall(t, h, path, "load-input", body, 201, &rec)
	replayCall(t, h, path, "load-input", body, 201, &repeat)
	replayCall(t, h, path, "load-input", []byte("different"), 409, nil)
	if rec != repeat || !rec.Ref.Valid() || rec.Kind != (contract.Ref{ID: "load-dataset", Version: "v1"}) {
		t.Fatal("invalid upload result")
	}
	for query, count := range map[string]int{path + "&offset=0": 1, "load-datasets?project_id=elsewhere&offset=0": 0, "samples?project_id=shop&offset=0": 0} {
		var page struct{ Items []k6Sample }
		replayCall(t, h, query, "", nil, 200, &page)
		if len(page.Items) != count || count == 1 && page.Items[0] != rec {
			t.Fatalf("unexpected listing %s: %+v", query, page)
		}
	}
	return rec
}

func checkLateLoadWindow(t *testing.T, h http.Handler, db *sql.DB, id, version string) {
	t.Helper()
	ctx := t.Context()
	var w contract.LoadObservation
	o := &w.Origin
	o.RunID = id
	var seq int64
	var start, end string
	var before, after string
	report := func(dst *string) {
		t.Helper()
		proxyOK(t, db.QueryRowContext(ctx, "SELECT body::text FROM reports WHERE run_id=$1 AND version='v1'", id).Scan(dst))
	}
	report(&before)
	proxyOK(t, db.QueryRowContext(ctx, `SELECT e.seq,e.step_key,e.attempt_id,a.operation_id,a.intent#>>'{intent,payload,method}',a.intent#>>'{intent,payload,endpoint}',
    e.payload#>>'{source,id}',e.payload#>>'{source,version}',e.payload->>'metric',e.payload->>'window_start',e.payload->>'window_end',
    e.payload->>'starts',e.payload->>'responses',e.payload->>'failed',e.payload->>'dropped_iterations'
    FROM run_events e JOIN attempts a USING(run_id,step_key,attempt_id)
    WHERE e.run_id=$1 AND e.kind='load_observation' AND e.payload->>'covered'='true' ORDER BY e.seq LIMIT 1`, id).Scan(
		&seq, &o.StepKey, &o.AttemptID, &o.OperationID, &o.Method, &o.Endpoint, &o.Source.ID, &o.Source.Version, &o.Metric,
		&start, &end, &w.Starts, &w.Responses, &w.Failed, &w.Dropped))
	var parseErr error
	w.Start, parseErr = time.Parse(time.RFC3339Nano, start)
	proxyOK(t, parseErr)
	w.End, parseErr = time.Parse(time.RFC3339Nano, end)
	proxyOK(t, parseErr)
	w.ReceivedAt = time.Now()
	w.Covered = true
	store := persistence.Runs{DB: db}
	proxyOK(t, store.RecordLateLoadWindow(ctx, w)) // already present as live evidence
	// Mask this interval only in the disposable fixture to simulate a missing window.
	_, err := db.ExecContext(ctx, "UPDATE run_events SET kind='fixture_gap' WHERE run_id=$1 AND seq=$2", id, seq)
	proxyOK(t, err)
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- store.RecordLateLoadWindow(ctx, w) }()
	}
	for range 2 {
		proxyOK(t, <-done)
	}
	changed := w
	changed.Starts++
	if !errors.Is(store.RecordLateLoadWindow(ctx, changed), persistence.ErrReceiptConflict) {
		t.Fatal("conflict accepted")
	}
	var page struct {
		Events []struct {
			Kind   string
			Window *struct {
				Start time.Time `json:"window_start"`
			} `json:"load_window"`
		}
	}
	replayCall(t, h, "runs/"+id+"/events?after_seq=0&limit=500&event_stream_version="+version, "", nil, 200, &page)
	n := 0
	for _, event := range page.Events {
		if event.Kind == "load_observation_late" {
			n++
			if event.Window == nil || !event.Window.Start.Equal(w.Start) {
				t.Fatal("wrong historical interval")
			}
		}
	}
	report(&after)
	if n != 1 || before != after {
		t.Fatalf("late count=%d, changed report=%v", n, before != after)
	}
}

// Both clients follow the same persisted stream. Closing one must not stop
// collection, and the caller also compares collector calls to committed events.
func checkIndependentReaders(t *testing.T, h http.Handler, id string) {
	t.Helper()
	var snap struct {
		Version string `json:"event_stream_version"`
	}
	path := "runs/" + id
	replayCall(t, h, path, "", nil, 200, &snap)
	url := "/api/v3/" + path + "/events?after_seq=0&limit=500&event_stream_version=" + snap.Version
	type event struct {
		Kind string
		Seq  int64
	}
	read := func(ctx context.Context) []int64 {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", url, nil))
		var page struct{ Events []event }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
			t.Fatalf("read events: %d", w.Code)
		}
		var seq []int64
		for _, e := range page.Events {
			if e.Kind == "collect_result" {
				seq = append(seq, e.Seq)
			}
		}
		return seq
	}
	first, closeFirst := context.WithCancel(t.Context())
	defer closeFirst()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		a := read(first)
		if len(a) == 0 {
			time.Sleep(75 * time.Millisecond)
			continue
		}
		b := read(t.Context())
		if len(b) == 0 || b[0] != a[0] || a[0] < 1 {
			t.Fatal("readers observed different identities", a, b)
		}
		closeFirst()
		for time.Now().Before(deadline) {
			time.Sleep(75 * time.Millisecond)
			if next := read(t.Context()); len(next) > len(b) && next[0] == a[0] {
				return
			}
		}
		break
	}
	t.Fatal("collection did not progress independently of its readers")
}

func verifyK6Admission(t *testing.T, handler http.Handler, db *sql.DB, plan planner.PlanRef, mode string, hits, other *atomic.Int32) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	body := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
	if mode == "latency_pair" || strings.HasPrefix(mode, "changed_") {
		replayCall(t, handler, "runs", "test:denied", body, 422, nil)
		var count int
		must(db.QueryRowContext(ctx, "SELECT count(*) FROM runs").Scan(&count))
		if count != 0 || hits.Load()+other.Load() != 0 {
			t.Fatal("unsupported pair or changed load binding admitted")
		}
		return
	}
	var run, repeat struct {
		ID string `json:"run_id"`
	}
	replayCall(t, handler, "runs", "test:k6", body, 202, &run)
	replayCall(t, handler, "runs", "test:k6", body, 202, &repeat)
	if run.ID == "" || run != repeat {
		t.Fatal("duplicate start")
	}
	deadline := time.Now().Add(25 * time.Second)
	if mode == "collect_ok" {
		checkIndependentReaders(t, handler, run.ID)
		mode = "completed"
	}
	if mode == "cancelled" {
		for {
			var seen bool
			must(db.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM run_events WHERE run_id=$1 AND kind='load_observation')", run.ID).Scan(&seen))
			if seen {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no live window before cancellation")
			}
			time.Sleep(25 * time.Millisecond)
		}
		var snapshot struct {
			Version string `json:"event_stream_version"`
		}
		path := "runs/" + run.ID
		replayCall(t, handler, path, "", nil, 200, &snapshot)
		replayCall(t, handler, path+"/cancel?event_stream_version="+snapshot.Version, "console-stop:"+snapshot.Version, persistence.Cancellation{Reason: "console_user_stop"}, 202, nil)
	}
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v3/runs/"+run.ID+"/report", nil))
		if w.Code == 409 {
			continue
		}
		var report struct {
			Result struct {
				Reason    string
				RunStatus string `json:"run_status"`
			}
		}
		must(json.Unmarshal(w.Body.Bytes(), &report))
		reason, expected := "load_completed", "completed"
		if mode == "observation_failed" {
			reason, expected = "load_observation_failed", "failed"
		}
		if mode == "error_limit" {
			reason, expected = "load_error_limit", "failed"
		}
		if mode == "cancelled" {
			reason, expected = "run_cancelled", "cancelled"
		}
		if w.Code != 200 || report.Result.Reason != reason || report.Result.RunStatus != expected || hits.Load() == 0 || other.Load() == 0 ||
			strings.Contains(w.Body.String(), "recording_") {
			t.Fatalf("hits=%d report %.900s", hits.Load(), w.Body.String())
		}
		checkLoadVersion(t, handler, run.ID, "v1.0.0")
		var monitor persistence.RunSnapshot
		replayCall(t, handler, "runs/"+run.ID, "", nil, 200, &monitor)
		if len(monitor.Steps) != 1 || monitor.Steps[0].LoadPolicy == nil || *monitor.Steps[0].LoadPolicy != (persistence.LoadPolicyView{WindowMS: 500, MaxAgeMS: 2000, MissingToleranceMS: 0, StopErrorBPS: 1000}) || monitor.OutcomeReason != reason {
			t.Fatalf("wrong frozen monitor policy or outcome: %+v", monitor)
		}
		if mode == "error_limit" && monitor.Steps[0].ErrorCode != reason {
			t.Fatalf("stop not linked to load step: %+v", monitor.Steps[0])
		}
		if mode == "completed" {
			path := "runs/" + run.ID + "/evidence"
			var evidence struct {
				IDs []string `json:"evidence_ids"`
			}
			replayCall(t, handler, path, "", nil, 200, &evidence)
			if len(evidence.IDs) != 1 {
				t.Fatalf("expected one summary, got %v", evidence)
			}
			var original provider.K6Summary
			replayCall(t, handler, path+"/"+evidence.IDs[0]+"/content", "", nil, 200, &original)
			if original.OperationID == "" || original.Starts == nil || *original.Starts != int64(hits.Load()) || original.P95MS == nil {
				t.Fatalf("invalid terminal summary: %+v", original)
			}
		}
		var released bool
		var attempts, windows int
		must(db.QueryRowContext(ctx, `SELECT slot_released_at IS NOT NULL AND EXISTS(SELECT FROM artifact_uses WHERE run_id=$1 AND released_at IS NOT NULL), (SELECT count(*) FROM attempts WHERE run_id=$1),
            (SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='load_observation' AND (payload->>'responses')::int>0)
            FROM runs WHERE run_id=$1`, run.ID).Scan(&released, &attempts, &windows))
		if !released || attempts != 1 || windows < 1 || mode != "completed" && hits.Load() >= 40 {
			t.Fatalf("release=%t attempts=%d windows=%d hits=%d", released, attempts, windows, hits.Load())
		}
		t.Logf("%s, %d windows, %d endpoint requests", reason, windows, hits.Load())
		return
	}
	t.Fatalf("no report for %s, hits=%d", run.ID, hits.Load())
}

func checkScriptFailure(t *testing.T, h http.Handler, db *sql.DB, plan planner.PlanRef, want string) {
	t.Helper()
	var accepted struct {
		ID string `json:"run_id"`
	}
	body := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
	replayCall(t, h, "runs", "test:k6", body, 202, &accepted)
	report := awaitReplay(t, h, accepted.ID)
	if report.Reason != want {
		t.Fatalf("expected %s, got %s", want, report.Reason)
	}
	var count int
	var safe bool
	err := db.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE kind='execution_receipt_recorded' AND payload#>>'{fact,error_code}'=$2 AND payload#>>'{fact,snapshot,Reclaimed}'='true'), bool_and(payload::text NOT LIKE '%missing_fixture%' AND payload::text NOT LIKE '%private script detail%') FROM run_events WHERE run_id=$1`, accepted.ID, want).Scan(&count, &safe)
	attempts, readErr := (persistence.Runs{DB: db}).RecoveryAttempts(t.Context(), accepted.ID)
	if readErr != nil || len(attempts) != 1 || !attempts[0].Reclaimed || attempts[0].NotDispatched || attempts[0].ToolFailure.Code() != want {
		t.Fatal("lost original script failure in recovery")
	}
	if err != nil || count != 1 || !safe {
		t.Fatalf("terminal receipts=%d redacted=%t err=%v", count, safe, err)
	}
}
