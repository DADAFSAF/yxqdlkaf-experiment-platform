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

func TestK6LiveProcess(t *testing.T) { testK6(t, "direct") }

func TestK6Admission(t *testing.T) {
	for _, mode := range []string{"completed", "error_limit", "cancelled", "latency_pair", "wrong_sample_digest", "changed_endpoint", "changed_script_version", "changed_scope", "reset_required"} {
		t.Run(mode, func(t *testing.T) { testK6(t, mode) })
	}
}

func testK6(t *testing.T, mode string) {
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
	if paired {
		script = []byte(`import exec from 'k6/execution';
 export default function(sample,send){ if(send(sample).status===409) exec.test.abort("fixture load exit"); }`)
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
	execution := &config.LoadExecutionSettings{Executable: binary, Workspace: workspace, CgroupRoot: group, Scripts: map[string]string{sha(script): path}}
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
			route := isolatedProxyRoute(t, os.Getenv("PG_V3_TEST_TOXIPROXY"), server.URL)
			endpoint = "http://" + route.Listen
			routes[0].Control = &route
			routes[0].ProxyName = "private-route"
			routes[0].ToolVersion = "2.13.0"
			routes[0].MaxDurationSeconds = 3
			routes[0].ControlBudgetMS = 2000
			seconds = 8
			intervention = 3
		}
	}
	settings.PreviewBindingsPath = replayConfig(t, config.PreviewSettings{Location: reg("generator"), LatencyTargets: routes, Load: &config.LoadSettings{Execution: execution, ToolVersion: "v1.0.0", ToolSHA256: hex.EncodeToString(hash.Sum(nil)),
		Targets: []config.LoadTarget{{Registration: reg("api"), Machine: reg("fixture"), ResetScope: reg("reset"), ObservationSource: reg("meter"), ProjectID: "shop",
			URL: endpoint + "/measured", Method: "POST", Script: config.LoadAsset{ID: "project-script", Version: "v1", SHA256: sha(script)},
			Sample: config.LoadAsset{ID: rec.Ref.ID, Version: rec.Ref.Version, SHA256: sampleDigest}, MaxIterationsPerSecond: 12, MaxVUs: 2, MaxDurationSeconds: seconds}}}})
	draft := map[string]any{"project_id": "shop", "name": "k6 isolated"}
	var endpointReset *resetEndpoint
	if strings.HasPrefix(mode, "reset_handoff") {
		endpointReset = newResetEndpoint(t, db, mode)
	}
	if mode == "reset_required" || mode == "reset_reservation" || endpointReset != nil {
		preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
		must(err)
		target := &preview.Load.Targets[0]
		target.ResetApproval = resetApproval()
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
			target.ResetApproval.Route = &contract.ResetRoute{Origin: endpointReset.origin, Provider: contract.Ref{ID: "infra-machine-reset", Version: "v1"}, Executor: contract.Ref{ID: "infra-http", Version: "v1"}}
		}
		if mode == "reset_reservation" {
			target.ResetApproval.Route = &contract.ResetRoute{Provider: contract.Ref{ID: "test-infra", Version: "v1"}, Executor: contract.Ref{ID: "test-http", Version: "v1"}}
		}
		draft["reset"] = resetSelection(*target)
		settings.PreviewBindingsPath = replayConfig(t, preview)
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
	controls := capability.LoadControls{WindowMS: 500, StableMS: 1000, MaxAgeMS: 2000, MinStartsPerSecond: 8, MaxVUs: 2, DurationSeconds: 4, IterationsPerSecond: 12, MaxP95MS: 1000, MinSuccessBPS: 9000, StopErrorBPS: 1000}
	step := map[string]any{"id": "load", "target": "api", "capability": capability.HTTPLoadRef, "parameters": controls,
		"inputs": map[string]any{"sample": map[string]any{"artifact": rec.Ref}}}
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
	draft["steps"] = steps
	replayCall(t, handler, "scenarios", "", draft, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, handler, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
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
		replayCall(t, handler, "runs", "test:unsupported", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 422, nil)
		service.Shutdown()
		service = nil
		checkLoadIntervention(t, settings, db, plan, mode, &injected)
		return
	}
	if mode == "summary_restart" || mode == "unpublished_restart" {
		service.Shutdown()
		service = nil
		verifySummaryRestart(t, settings, db, plan, &hits, mode == "unpublished_restart")
		return
	}
	if mode != "direct" {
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
	if mode == "latency_pair" || mode == "wrong_sample_digest" || strings.HasPrefix(mode, "changed_") {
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
