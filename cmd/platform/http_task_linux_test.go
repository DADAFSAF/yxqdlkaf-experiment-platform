package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

const taskTrace = "00-11111111111111111111111111111111-2222222222222222-01"

func TestHTTPTaskContract(t *testing.T) {
	for _, mode := range []string{"bad-flag-restart", "terminal-conflict", "terminal-restart", "accepted-stop-restart", "release-stale-restart", "release-restart", "stop-release-restart", "release-limit-restart", "cleanup-budget-restart", "inspect-timeout", "server-swap-restart", "cancel-restart", "expired-restart", "released-restart", "concurrent", "missing-release", "partial", "server-partial-start", "foreign", "observe", "server-observe", "observe-restart", "pending-restart", "timeout-restart", "stop-restart", "normal", "lost", "timeout", "redirect", "rate", "wrong-owner", "cancel", "restart", "disconnect", "remote-failure", "post-query", "post-lost-start", "delayed-release", "stale", "cancel-post", "duplicate", "missing-token", "expired-cleanup", "server-start", "server-lost", "server-restart", "server-timeout", "server-stale", "server-kill", "server-review", "server-slow", "server-replaced", "server-foreign", "tools-default", "tools-explicit", "tools-disabled", "tools-ambiguous", "tools-unique", "tools-retired", "tools-restart", "tools-missing", "tools-stop-drift-restart", "tools-version-restart"} {
		t.Run(mode, func(t *testing.T) { testHTTPTask(t, mode, false) })
	}
}

func TestPriorOrderRecovery(t *testing.T) {
	for _, mode := range []string{"tools-restart", "tools-missing", "tools-stop-drift-restart", "tools-version-restart"} {
		t.Run(mode, func(t *testing.T) { testHTTPTask(t, mode, true) })
	}
}

func testHTTPTask(t *testing.T, mode string, oldOrder bool) {
	task := config.HTTPTask{Registration: config.Registration{Authority: "test", ID: "target", Revision: "1"}, ProjectID: "shop",
		Start: "/jobs", Inspect: "/jobs/{handle}", Stop: "/jobs/{handle}", StopMethod: "DELETE", RequestKey: "request", TimeoutKey: "ttl", Handle: "job", Status: "phase", Released: "released",
		States: map[string]string{"OK": "succeeded", "BUSY": "running", "FAIL": "failed", "STOP": "cancelled"}, Evidence: map[string]string{"count": "total"}}
	if mode == "lost" || mode == "timeout" {
		task.Start = "/v2/start"
		task.Inspect = "/v2/state/{handle}"
		task.Stop = "/v2/{handle}/stop"
		task.StopMethod = "POST"
		task.RequestKey = "key"
		task.TimeoutKey = "seconds"
		task.Handle = "id"
		task.Status = "state"
		task.Released = "clean"
		task.Evidence["count"] = "rows"
	}
	observeOnly := mode == "observe" || mode == "server-observe" || mode == "observe-restart"
	if observeOnly {
		task.Stop, task.StopMethod = "", ""
	}
	task.CredentialEnv = "PG_TASK_TOKEN_TEST"
	t.Setenv(task.CredentialEnv, "fixture-secret")
	if mode == "post-query" || mode == "post-lost-start" || mode == "cancel-post" {
		task.InspectMethod = "POST"
		task.Inspect = task.Start
	}
	if mode == "missing-token" {
		t.Setenv(task.CredentialEnv, "")
	}
	var writes, reads, stops, other atomic.Int32
	serverID := strings.HasPrefix(mode, "server-")
	if serverID {
		task.Lookup = "/by-key/{operation}"
		task.InstanceID = "worker-A"
	}
	accepted := make(chan struct{}, 1)
	unblock := make(chan struct{})
	stopPending := make(chan struct{}, 1)
	releaseStop := make(chan struct{})
	resumeStop := sync.OnceFunc(func() { close(releaseStop) })
	var available atomic.Bool
	var lookups, rejectedStops, rejectedReads atomic.Int32
	var operation atomic.Value
	var owner atomic.Value
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serverID {
			if r.Header.Get("If-Task-Instance") != "worker-A" || r.Header.Get("X-Task-Nonce") == "" {
				t.Error("missing target condition")
				w.WriteHeader(412)
				return
			}
			// The replacement takes the original address after the ownership
			// check. It must reject the operation before applying any effect.
			if mode == "server-swap-restart" && reads.Load() > 0 {
				switch {
				case r.Method == task.StopMethod && r.URL.Path == "/jobs/assigned-42":
					rejectedStops.Add(1)
				case r.Method == http.MethodGet && r.URL.Path == "/jobs/assigned-42":
					rejectedReads.Add(1)
				default:
					other.Add(1)
				}
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			w.Header().Set("X-Task-Instance", task.InstanceID)
			w.Header().Set("X-Task-Nonce", r.Header.Get("X-Task-Nonce"))
		}
		if r.Header.Get("Traceparent") != taskTrace || r.Header.Get("Tracestate") != "test=first" {
			t.Errorf("trace lost: %s", r.Header.Get("Traceparent"))
		}
		if r.Header.Get("Authorization") != "Bearer fixture-secret" {
			t.Error("missing test credential")
			w.WriteHeader(401)
			return
		}
		if r.Method == "POST" && r.URL.Path == task.Start && r.Header.Get("Idempotency-Key") != "" {
			writes.Add(1)
			var body map[string]any
			id := r.Header.Get("Idempotency-Key")
			if json.NewDecoder(r.Body).Decode(&body) != nil || id == "" || body[task.RequestKey] != id || body[task.TimeoutKey] == nil {
				t.Error("invalid request")
			}
			operation.Store(id)
			if serverID {
				id = "assigned-42"
			}
			owner.Store(id)
			if mode == "server-kill" {
				select {
				case accepted <- struct{}{}:
				default:
				}
				<-unblock
				return
			}
			if mode == "disconnect" || mode == "post-lost-start" {
				c, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					c.Close()
				}
				return
			}
			if mode == "lost" || mode == "server-review" || mode == "server-lost" || mode == "server-stale" {
				w.WriteHeader(503)
				return
			}
			if mode == "redirect" {
				w.Header().Set("Location", "/forbidden")
				w.WriteHeader(307)
				return
			}
			if mode == "server-partial-start" {
				w.WriteHeader(http.StatusPartialContent)
			}
			if mode == "wrong-owner" {
				id = "another"
			}
			json.NewEncoder(w).Encode(map[string]string{task.Handle: id, task.RequestKey: operation.Load().(string)})
			return
		}
		id, _ := owner.Load().(string)
		op, _ := operation.Load().(string)
		if serverID && r.Method == "GET" && r.URL.Path == "/by-key/"+op {
			if mode == "server-review" && !available.Load() {
				lookups.Add(1)
				w.WriteHeader(404)
				return
			}
			if lookups.Add(1) == 1 && mode == "server-stale" {
				op = "other"
				id = "foreign"
			}
			json.NewEncoder(w).Encode(map[string]string{task.Handle: id, task.RequestKey: op})
			return
		}
		if r.Method == task.StopMethod && r.URL.Path == strings.Replace(task.Stop, "{handle}", id, 1) {
			stops.Add(1)
			if mode == "cancel" || mode == "cancel-post" {
				select {
				case stopPending <- struct{}{}:
				default:
				}
				select {
				case <-releaseStop:
				case <-r.Context().Done():
					return
				}
			}
			w.WriteHeader(204)
			return
		}
		if task.InspectMethod == "POST" {
			var q map[string]string
			if r.Method != "POST" || r.Header.Values("Idempotency-Key") != nil || r.URL.Path != task.Inspect || json.NewDecoder(r.Body).Decode(&q) != nil || q[task.Handle] != id || len(q) != 1 {
				other.Add(1)
				w.WriteHeader(400)
				return
			}
		} else if r.Method != "GET" || r.URL.Path != strings.Replace(task.Inspect, "{handle}", id, 1) {
			other.Add(1)
			w.WriteHeader(400)
			return
		}
		n := reads.Add(1)
		if mode == "partial" && n == 1 {
			w.WriteHeader(http.StatusPartialContent)
		}
		if mode == "foreign" && !available.Load() {
			id = "foreign"
		}
		if mode == "server-foreign" && !available.Load() {
			op = "not-this-run"
		}
		if mode == "server-replaced" {
			if n == 1 {
				w.Header().Set("X-Task-Instance", "worker-B")
			}
			if n == 2 {
				w.Header().Set("X-Task-Nonce", "old")
			}
		}
		if (mode == "server-slow" || mode == "inspect-timeout" || mode == "cancel" || mode == "cancel-post") && n == 1 {
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
			return
		}
		if mode == "rate" && n == 1 {
			w.WriteHeader(429)
			return
		}
		if mode == "post-query" && n == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		if mode == "stale" && n == 1 {
			id = "unrelated"
		}
		if mode == "duplicate" && n == 1 {
			w.Write([]byte(`{"` + task.Handle + `":"other","` + task.Handle + `":"` + id + `","phase":"OK","released":true}`))
			return
		}
		if mode == "bad-flag-restart" && !available.Load() {
			json.NewEncoder(w).Encode(map[string]any{task.Handle: id, task.Status: "BUSY", task.Released: "true"})
			return
		}
		if mode == "terminal-conflict" && n == 1 {
			json.NewEncoder(w).Encode(map[string]any{task.Handle: id, task.Status: "FAIL", task.Released: false})
			return
		}
		if mode == "missing-release" && n == 1 {
			json.NewEncoder(w).Encode(map[string]any{task.Handle: id, task.Status: "OK"})
			return
		}
		state := "OK"
		// A stale running read must not lead to a stop of an exited task.
		if mode == "missing-release" && n < 7 || mode == "release-stale-restart" && n > 1 {
			state = "BUSY"
		}
		if mode == "remote-failure" || mode == "terminal-conflict" && n >= 3 || mode == "terminal-restart" && !available.Load() {
			state = "FAIL"
		}
		if mode == "stop-release-restart" || mode == "server-swap-restart" || observeOnly && n < 7 || mode == "pending-restart" || mode == "timeout-restart" || mode == "stop-restart" || mode == "server-timeout" || mode == "timeout" || mode == "cancel" || mode == "cancel-post" || mode == "restart" || mode == "server-restart" || mode == "server-kill" || mode == "tools-restart" {
			state = "BUSY"
			if stops.Load() > 0 && (mode != "stop-release-restart" || n > 2) {
				state = "STOP"
			}
		}
		if mode == "accepted-stop-restart" {
			state = "STOP"
			if n == 1 {
				state = "BUSY"
			}
		}
		json.NewEncoder(w).Encode(map[string]any{task.RequestKey: op, task.Handle: id, task.Status: state, task.Released: state != "BUSY" && (mode != "expired-cleanup" || n >= 7) && (mode != "delayed-release" || n > 1) && releaseReady(mode, n), task.Evidence["count"]: 7, "private": "omit"})
	}))
	defer service.Close()
	defer close(unblock)
	defer resumeStop()
	task.Origin = service.URL
	settings := config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, config.PreviewSettings{HTTPTasks: []config.HTTPTask{task}})}
	if mode == "server-kill" {
		killDuringHTTPStart(t, settings, accepted)
		if writes.Load() != 1 || lookups.Load() != 1 || reads.Load() != 2 || stops.Load() != 1 || other.Load() != 0 {
			t.Fatalf("restart counts %d %d %d %d %d", writes.Load(), lookups.Load(), reads.Load(), stops.Load(), other.Load())
		}
		return
	}
	project, target := task.ProjectID, task.ID
	if mode == "cancel" || mode == "tools-restart" {
		project, target = callerRegistration(t)
	}
	var h http.Handler
	var db *sql.DB
	var shutdown func()
	tools := strings.HasPrefix(mode, "tools-")
	if tools {
		_, initDB, err := configureService(t.Context(), settings, true)
		proxyOK(t, err)
		initDB.Close()
		h, db, err = configureWithCatalog(t.Context(), settings, false, taskCatalog(t, mode))
		proxyOK(t, err)
		defer db.Close()
		shutdown = sync.OnceFunc(h.(*serviceWithShutdown).Shutdown)
		defer shutdown()
	} else {
		h, db = replayService(t, settings)
		shutdown = h.(*serviceWithShutdown).Shutdown
	}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	seconds := 5
	if mode == "missing-release" || observeOnly && mode != "observe-restart" || mode == "foreign" || mode == "server-foreign" || mode == "timeout" || mode == "server-review" || mode == "server-slow" || mode == "server-timeout" || mode == "expired-cleanup" {
		seconds = 1
	}
	step := map[string]any{"id": "work", "capability": capability.HTTPTaskRef, "target": target, "parameters": map[string]int{"timeoutSeconds": seconds}}
	selected := contract.Ref{ID: "http-task", Version: "v1"}
	basis := "default"
	if mode == "tools-explicit" || mode == "tools-disabled" {
		selected = contract.Ref{ID: "alternative", Version: "v2"}
		step["provider"] = selected
		basis = "explicit"
	}
	if mode == "tools-unique" {
		selected = contract.Ref{ID: "alternative", Version: "v2"}
		basis = "unique"
	}
	replayCall(t, h, "scenarios", "", map[string]any{"project_id": project, "name": "task", "steps": []any{step}}, 201, &scene)
	request := map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}
	if mode == "tools-ambiguous" || mode == "tools-retired" {
		var failure struct{ Field string }
		replayCall(t, h, "plans", "", request, 422, &failure)
		if failure.Field != "provider" || writes.Load()+reads.Load()+stops.Load() != 0 {
			t.Fatalf("invalid selection %+v", failure)
		}
		return
	}
	var preview struct {
		planner.PlanRef
		Bindings []struct {
			Provider contract.Ref
			Basis    string
		}
	}
	replayCall(t, h, "plans", "", request, 201, &preview)
	plan := preview.PlanRef
	if len(preview.Bindings) != 1 || preview.Bindings[0].Provider != selected || preview.Bindings[0].Basis != basis {
		t.Fatalf("wrong preview %+v", preview)
	}
	if tools {
		saved, err := (persistence.Scenarios{DB: db}).Find(t.Context(), scene.Configuration.Ref)
		proxyOK(t, err)
		want := contract.Ref{}
		if basis == "explicit" {
			want = selected
		}
		if saved.Steps[0].Provider != want {
			t.Fatal("rewrote scene provider")
		}
		frozen, err := (persistence.Plans{DB: db}).Find(t.Context(), plan.ID)
		proxyOK(t, err)
		if frozen.Execution.Steps[0].Binding.Provider != selected || string(frozen.Execution.Steps[0].Basis) != basis {
			t.Fatal("wrong frozen tool or selection basis")
		}
	}
	if oldOrder {
		plan = priorOrderPlan(t, persistence.Plans{DB: db}, plan, 0, task).PlanRef
	}
	if writes.Load() != 0 || reads.Load() != 0 {
		t.Fatal("preview performed IO")
	}
	var run struct {
		ID string `json:"run_id"`
	}
	if mode == "tools-missing" || mode == "restart" || strings.HasSuffix(mode, "-restart") {
		operation.Store("original")
		owner.Store("original")
		if serverID {
			owner.Store("assigned-42")
		}
		// Stop every worker before seeding the interrupted operation. All
		// subsequent manual reviews must go through the recovered service.
		shutdown()
		recoverySettings := settings
		if mode == "tools-stop-drift-restart" {
			changed := task
			changed.StopMethod = "POST"
			recoverySettings.PreviewBindingsPath = replayConfig(t, config.PreviewSettings{HTTPTasks: []config.HTTPTask{changed}})
		}
		h, db = restartTask(t, db, recoverySettings, plan, mode)
		if mode == "accepted-stop-restart" || mode == "release-stale-restart" || mode == "release-restart" || mode == "stop-release-restart" || mode == "release-limit-restart" {
			verifyReleaseRecovery(t, db, mode, reads.Load(), stops.Load(), writes.Load()+other.Load())
			return
		}
		if mode == "cleanup-budget-restart" {
			if writes.Load()+reads.Load()+other.Load()+stops.Load() != 0 {
				t.Fatal("expired automatic cleanup issued a request")
			}
			// Only a new explicit review can query this task, without granting a stop.
			actual := reviewOriginalTask(t, h, db, "original-run")
			if actual.State != "confirmed" || reads.Load() != 1 || writes.Load()+stops.Load()+other.Load() != 0 {
				t.Fatalf("review after expired cleanup: %+v reads=%d writes=%d stops=%d", actual, reads.Load(), writes.Load(), stops.Load())
			}
			return
		}
		if mode == "server-swap-restart" {
			if writes.Load()+other.Load()+stops.Load() != 0 || lookups.Load() != 1 || reads.Load() != 1 || rejectedStops.Load() != 1 || rejectedReads.Load() != 1 {
				t.Fatalf("replacement calls: start=%d stop=%d other=%d lookup=%d inspect=%d rejected=%d/%d", writes.Load(), stops.Load(), other.Load(), lookups.Load(), reads.Load(), rejectedStops.Load(), rejectedReads.Load())
			}
			return
		}
		if mode == "cancel-restart" || mode == "expired-restart" || mode == "released-restart" {
			if reads.Load() != 1 || writes.Load()+stops.Load()+other.Load() != 0 {
				t.Fatalf("unexpected recovery calls: reads=%d writes=%d stops=%d other=%d", reads.Load(), writes.Load(), stops.Load(), other.Load())
			}
			return
		}
		if mode == "bad-flag-restart" {
			if reads.Load() != 1 || writes.Load()+other.Load()+stops.Load() != 0 {
				t.Fatalf("malformed observation authorized control: reads=%d stops=%d", reads.Load(), stops.Load())
			}
			available.Store(true)
			result := reviewOriginalTask(t, h, db, "original-run")
			if result.State != "confirmed" || reads.Load() != 2 || writes.Load()+other.Load()+stops.Load() != 0 {
				t.Fatalf("read-only review after invalid flag: %+v", result)
			}
			return
		}
		if mode == "terminal-restart" {
			checkTerminalConflict(t, db, "original-run", "succeeded")
			if reads.Load() != 1 || writes.Load()+other.Load()+stops.Load() != 0 {
				t.Fatal("restart did more than one original read")
			}
			available.Store(true)
			result := reviewOriginalTask(t, h, db, "original-run")
			if result.State != "confirmed" || reads.Load() != 2 || writes.Load()+other.Load()+stops.Load() != 0 {
				t.Fatalf("original review: %+v reads=%d", result, reads.Load())
			}
			return
		}
		if mode == "observe-restart" || mode == "pending-restart" || mode == "stop-restart" {
			if reads.Load() != 1 || writes.Load()+stops.Load()+other.Load() != 0 {
				t.Fatalf("must only inspect after restart: reads=%d writes=%d stops=%d other=%d", reads.Load(), writes.Load(), stops.Load(), other.Load())
			}
			return
		}
		if missingOriginalTool(mode) {
			if reads.Load()+writes.Load()+stops.Load()+other.Load() != 0 {
				t.Fatal("used replacement tool")
			}
			h.(*serviceWithShutdown).Shutdown()
			proxyOK(t, db.Close())
			restored, reopened, err := configureWithCatalog(t.Context(), settings, false, taskCatalog(t, "tools-replaced"))
			proxyOK(t, err)
			defer reopened.Close()
			defer restored.(*serviceWithShutdown).Shutdown()
			if reads.Load() != 0 {
				t.Fatal("isolated task queried without request")
			}
			actual := reviewOriginalTask(t, restored, reopened, "original-run")
			if actual.State != "confirmed" || reads.Load() != 1 || writes.Load()+stops.Load()+other.Load() != 0 {
				t.Fatalf("restored review %+v reads %d", actual, reads.Load())
			}
			checkToolEvents(t, restored, "original-run", selected)
			return
		}
		if (serverID && lookups.Load() != 1) || writes.Load() != 0 || stops.Load() != 1 || reads.Load() != 2 {
			t.Fatalf("restart: POST %d GET %d DELETE %d", writes.Load(), reads.Load(), stops.Load())
		}
		return
	}
	original := h
	var submits atomic.Int32
	h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/runs" {
			r.Header.Set("Traceparent", taskTrace)
			r.Header.Set("Tracestate", "test=first")
			if submits.Add(1) > 1 && mode != "concurrent" {
				r.Header.Set("Traceparent", "invalid")
				r.Header.Set("Tracestate", "test=second")
			}
		}
		original.ServeHTTP(w, r)
	})
	if mode == "concurrent" {
		run.ID = concurrentTaskSubmission(t, h, plan)
	}
	for range 2 {
		replayCall(t, h, "runs", "test:task", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	}
	if mode == "cancel" || mode == "cancel-post" {
		for end := time.Now().Add(3 * time.Second); reads.Load() == 0 && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		path := "runs/" + run.ID
		var snapshot struct {
			Version string `json:"event_stream_version"`
		}
		replayCall(t, h, path, "", nil, 200, &snapshot)
		replayCall(t, h, path+"/cancel?event_stream_version="+snapshot.Version, "console-stop:"+snapshot.Version, persistence.Cancellation{Reason: "console_user_stop"}, 202, nil)
		select {
		case <-stopPending:
		case <-time.After(4 * time.Second):
			t.Fatal("stop did not reach original task")
		}
		verifyPendingStop(t, h, db, run.ID, snapshot.Version)
		resumeStop()
	}
	if mode == "foreign" || mode == "server-review" || mode == "server-foreign" {
		var isolated bool
		for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
			proxyOK(t, db.QueryRow("SELECT status='needs_review' FROM runs WHERE run_id=$1", run.ID).Scan(&isolated))
			if isolated {
				break
			}
		}
		if !isolated || stops.Load() != 0 || other.Load() != 0 || mode == "server-review" && (lookups.Load() == 0 || reads.Load() != 0) || mode == "server-foreign" && (lookups.Load() != 0 || reads.Load() == 0) {
			t.Fatalf("unresolved task not isolated: isolated=%v reads=%d stops=%d", isolated, reads.Load(), stops.Load())
		}
		checkWaitEvidence(t, h, db, run.ID)
		before := reads.Load()
		available.Store(true)
		actual := reviewOriginalTask(t, h, db, run.ID)
		if actual.State != "confirmed" || writes.Load() != 1 || reads.Load() != before+1 || stops.Load() != 0 {
			t.Fatalf("review %+v reads %d stops %d", actual, reads.Load(), stops.Load())
		}
		var code string
		proxyOK(t, db.QueryRow("SELECT coalesce(error_code,'') FROM step_runs WHERE run_id=$1", run.ID).Scan(&code))
		if code != "task_wait_timeout" {
			t.Fatalf("lost local timeout %s", code)
		}
		return
	}
	var status, reason string
	for end := time.Now().Add(9 * time.Second); time.Now().Before(end); {
		proxyOK(t, db.QueryRowContext(t.Context(), "SELECT status,coalesce(error_code,'') FROM step_runs WHERE run_id=$1", run.ID).Scan(&status, &reason))
		if status == "succeeded" || status == "failed" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if mode == "missing-token" {
		if status != "failed" || reason != "credential_unavailable" || writes.Load()+reads.Load()+stops.Load()+other.Load() != 0 {
			t.Fatalf("missing token: %s %s", status, reason)
		}
		attempts, err := (persistence.Runs{DB: db}).RecoveryAttempts(t.Context(), run.ID)
		proxyOK(t, err)
		if len(attempts) != 1 || !attempts[0].NotDispatched || attempts[0].StartErrorCode != reason {
			t.Fatal("original failure missing from recovery")
		}
		var public struct {
			Steps []struct {
				Code string `json:"error_code"`
			}
		}
		replayCall(t, h, "runs/"+run.ID, "", nil, 200, &public)
		if len(public.Steps) != 1 || public.Steps[0].Code != reason {
			t.Fatal("step error missing from progress")
		}
		return
	}
	if mode == "server-slow" || mode == "cancel" || mode == "cancel-post" {
		verifyInterruptedInspection(t, db, run.ID)
	}
	if mode == "inspect-timeout" {
		var starts, gaps, outages int
		proxyOK(t, db.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE payload#>>'{fact,call,action}'='start' AND payload#>>'{fact,launch_timing,waiting_at}' IS NOT NULL
 AND payload#>>'{fact,launch_timing,acquired_at}' IS NOT NULL AND payload#>>'{fact,launch_timing,claimed_at}' IS NOT NULL),
 count(*) FILTER (WHERE payload#>>'{fact,call,action}'='inspect' AND payload#>>'{fact,error_code}'='deadline_exceeded'),
 count(*) FILTER (WHERE payload#>>'{fact,call,wait_failure}'='storage_outage')
 FROM run_events WHERE run_id=$1 AND kind='execution_receipt_recorded'`, run.ID).Scan(&starts, &gaps, &outages))
		if starts != 1 || gaps != 1 || outages != 0 || reads.Load() < 2 {
			t.Fatalf("timed launches=%d gaps=%d outages=%d reads=%d", starts, gaps, outages, reads.Load())
		}
	}
	if mode == "server-replaced" && reads.Load() < 3 {
		t.Fatal("accepted stale or replacement response")
	}
	expected := map[string]int32{"server-partial-start": 1, "server-stale": 2, "server-lost": 1}[mode]
	if lookups.Load() != expected {
		t.Fatalf("unexpected lookups %d, expected %d", lookups.Load(), expected)
	}
	if (mode == "server-slow" || mode == "missing-release" || observeOnly) && reason != "task_wait_timeout" {
		t.Fatalf("timeout lost: %s", reason)
	}
	want := "succeeded"
	if mode == "terminal-conflict" {
		if reads.Load() != 3 || reason != "remote_failed" || stops.Load() != 0 {
			t.Fatalf("conflicting success accepted: reads=%d stops=%d reason=%s", reads.Load(), stops.Load(), reason)
		}
	}
	if mode == "terminal-conflict" || mode == "missing-release" || observeOnly || mode == "server-slow" || mode == "server-timeout" || mode == "timeout" || mode == "cancel" || mode == "cancel-post" || mode == "remote-failure" || mode == "expired-cleanup" {
		want = "failed"
	}
	if status != want || writes.Load() != 1 || reads.Load() < 1 || other.Load() != 0 || (mode == "server-timeout" || mode == "timeout" || mode == "cancel" || mode == "cancel-post") != (stops.Load() == 1) || stops.Load() > 1 {
		t.Fatalf("status %s %s start %d inspect %d stop %d unexpected %d", status, reason, writes.Load(), reads.Load(), stops.Load(), other.Load())
	}
	var proof bool
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT 1 FROM run_events WHERE run_id=$1 AND payload#>>'{fact,snapshot,RemoteFacts,evidence,count}'='7' AND payload::text NOT LIKE '%omit%')`, run.ID).Scan(&proof))
	report := awaitReplay(t, h, run.ID)
	if mode == "terminal-conflict" {
		checkTerminalConflict(t, db, run.ID, "failed")
		checkHistoricalTaskConflict(t, h, db, run.ID)
	}
	if mode == "cancel" || mode == "cancel-post" {
		replayCall(t, h, "runs/"+run.ID+"/cancel", "after-terminal:"+run.ID, persistence.Cancellation{Reason: "no further work"}, 200, nil)
		if stops.Load() != 1 {
			t.Fatal("duplicate stop after completion")
		}
	}
	if len(report.Remote) != 1 || report.Remote[0].OperationID != owner.Load() || report.Remote[0].TaskID != "" || mode == "normal" && report.Reason != "task_completed" {
		t.Fatalf("wrong report %+v", report)
	}
	if (mode == "partial" || mode == "duplicate" || mode == "rate" || mode == "stale" || mode == "post-query" || mode == "delayed-release") && reads.Load() < 2 {
		t.Fatal("premature acceptance")
	}
	var safe bool
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT request_spec->'body'->>$2=external_idem_key AND request_spec_digest IS NOT NULL AND intent::text NOT LIKE '%fixture-secret%' AND NOT EXISTS(SELECT 1 FROM run_events WHERE run_id=$1 AND payload::text LIKE '%fixture-secret%') FROM attempts WHERE run_id=$1`, run.ID, task.RequestKey).Scan(&safe))
	if !safe {
		t.Fatal("unbound spec or persisted credentials")
	}
	if tools {
		checkToolEvents(t, h, run.ID, selected)
	}
	if !proof {
		t.Fatal("missing mapped evidence")
	}
}

func concurrentTaskSubmission(t *testing.T, h http.Handler, plan planner.PlanRef) string {
	t.Helper()
	data, err := json.Marshal(map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest})
	proxyOK(t, err)
	start := make(chan struct{})
	records := make([]*httptest.ResponseRecorder, 6)
	var workers sync.WaitGroup
	for i := range records {
		workers.Go(func() {
			req := httptest.NewRequest("POST", "/api/v3/runs", bytes.NewReader(data))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", "test:task")
			records[i] = httptest.NewRecorder()
			<-start
			h.ServeHTTP(records[i], req)
		})
	}
	close(start)
	workers.Wait()
	var first string
	for _, r := range records {
		var reply struct {
			ID string `json:"run_id"`
		}
		if r.Code != 202 || json.Unmarshal(r.Body.Bytes(), &reply) != nil || reply.ID == "" || first != "" && reply.ID != first {
			t.Fatalf("concurrent same key: %d %s", r.Code, r.Body.String())
		}
		first = reply.ID
	}
	return first
}

func checkWaitEvidence(t *testing.T, h http.Handler, db *sql.DB, run string) {
	t.Helper()
	var snapshot struct {
		Version string `json:"event_stream_version"`
	}
	path := "runs/" + run
	replayCall(t, h, path, "", nil, 200, &snapshot)
	var page struct {
		Events []struct {
			Kind, Action string
			WaitFailure  string `json:"wait_failure"`
		}
	}
	replayCall(t, h, path+"/events?after_seq=0&event_stream_version="+snapshot.Version, "", nil, 200, &page)
	var seen bool
	for _, e := range page.Events {
		if e.Kind == "execution_call_recorded" && e.Action == "inspect" && e.WaitFailure == "task_wait_timeout" {
			seen = true
		}
	}
	var reason string
	proxyOK(t, db.QueryRow("SELECT coalesce(outcome_reason,'') FROM runs WHERE run_id=$1", run).Scan(&reason))
	if !seen || reason != "task_wait_timeout" {
		t.Fatalf("timeout before review: public=%v reason=%q", seen, reason)
	}
}
func missingOriginalTool(mode string) bool {
	return mode == "tools-missing" || mode == "tools-stop-drift-restart" || mode == "tools-version-restart"
}

func seedInterruptedTask(t *testing.T, db *sql.DB, ref planner.PlanRef, mode string) (contract.OperationIntent, planner.ExecutionStep) {
	t.Helper()
	ctx := t.Context()
	store := persistence.Runs{DB: db}
	plan, err := (persistence.Plans{DB: db}).Find(ctx, ref.ID)
	proxyOK(t, err)
	step := plan.Execution.Steps[0]
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, err = store.Accept(ctx, persistence.Admission{RunID: "original-run", Traceparent: taskTrace, Tracestate: "test=first", Source: "api", RequestID: "req", IdempotencyKey: "test:restart", PlanGeneration: ref.Generation, AcceptedAt: now, ArtifactRetention: time.Hour, Submission: persistence.Submission{PlanID: ref.ID, PlanDigest: ref.Digest}})
	proxyOK(t, err)
	deadline := now.Add(5 * time.Second)
	if mode == "expired-restart" || mode == "released-restart" {
		deadline = now.Add(time.Second)
	}
	proxyOK(t, store.RecordStepWindow(ctx, "original-run", step.ID, persistence.StepWindow{Eligible: now, Deadline: deadline}))
	binding, err := json.Marshal(step.Binding)
	proxyOK(t, err)
	op := contract.OperationIntent{RunID: "original-run", StepKey: step.ID, AttemptID: "attempt", OperationID: "original", AttemptNo: 1, Action: contract.ActionStart, Provider: step.Binding.ProviderImplementation, Executor: step.Binding.ExecutorImplementation, Binding: binding, BindingDigest: step.Binding.ContractDigest, Payload: step.Intent, RecordedAt: now, Deadline: deadline}
	proxyOK(t, capability.IdentifyHTTPTask(&op))
	proxyOK(t, store.StoreIntent(ctx, op, nil))
	call := contract.StartCall{RequestID: "first", Intent: op}
	wrong := call.ExecutionCall()
	wrong.Tool.Version = "v99"
	if !errors.Is(store.RecordCall(ctx, wrong), persistence.ErrReceiptConflict) {
		t.Fatal("accepted mismatched declaration")
	}
	proxyOK(t, store.RecordCall(ctx, call.ExecutionCall()))
	proxyOK(t, store.ValidateStartDispatch(ctx, op, call.ExecutionCall()))
	var saved string
	proxyOK(t, db.QueryRowContext(ctx, "SELECT request_spec_digest FROM attempts WHERE attempt_id='attempt'").Scan(&saved))
	_, err = db.ExecContext(ctx, "UPDATE attempts SET request_spec_digest=repeat('f',64) WHERE attempt_id='attempt'")
	proxyOK(t, err)
	if !errors.Is(store.ValidateStartDispatch(ctx, op, call.ExecutionCall()), persistence.ErrReceiptConflict) {
		t.Fatal("accepted mutated request digest")
	}
	_, err = db.ExecContext(ctx, "UPDATE attempts SET request_spec_digest=$1 WHERE attempt_id='attempt'", saved)
	proxyOK(t, err)
	if mode == "cleanup-budget-restart" {
		// Manual review must reference real, committed evidence from before the interruption.
		proxyOK(t, store.RecordReceipt(ctx, contract.ReceiptFact{Call: call.ExecutionCall(), ResultID: "started", Delivery: contract.Dispatched, StartHandle: op.OperationID, ObservedAt: time.Now()}))
	}
	call.RequestID = "another"
	if !errors.Is(store.RecordCall(ctx, call.ExecutionCall()), persistence.ErrCallAlreadyRecorded) {
		t.Fatal("duplicate start allowed")
	}
	return op, step
}

func TestHTTPTaskStopAuthorization(t *testing.T) {
	t.Run("late-exit", func(t *testing.T) { checkHTTPTaskStopAuthorization(t, false) })
	t.Run("outage-backfill", func(t *testing.T) { checkHTTPTaskStopAuthorization(t, true) })
}

func checkHTTPTaskStopAuthorization(t *testing.T, backfill bool) {
	t.Helper()
	calls := new(admissionCalls)
	settings := admissionTaskSettings(t, calls)
	h, db := replayService(t, settings)
	plan := freezeAdmissionTask(t, h)
	h.(*serviceWithShutdown).Shutdown()
	ctx := t.Context()
	store := persistence.Runs{DB: db}
	service, _, stop, err := assembleRecording(ctx, store, new(runtime.AdmissionGate), settings, &startupRecovery{})
	proxyOK(t, err)
	defer stop()
	router := service.(*runtime.TrafficRuntime).Dispatch.Router
	op, _ := seedInterruptedTask(t, db, plan, "restart")
	check := contract.ControlCall{RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, OperationID: op.OperationID,
		Provider: op.Provider, Executor: op.Executor, Binding: op.Binding, BindingDigest: op.BindingDigest,
		Action: contract.ActionInspect, RequestID: "in-flight", Handle: op.OperationID, Deadline: op.Deadline}
	proxyOK(t, store.RecordCall(ctx, check.ExecutionCall()))

	// Two stale recovery decisions for one attempt have different request IDs.
	type attempt struct {
		call contract.ControlCall
		err  error
	}
	results := make(chan attempt, 2)
	start := make(chan struct{})
	for _, id := range []string{"stop-a", "stop-b"} {
		c := check
		c.Action, c.RequestID = contract.ActionStop, id
		go func() {
			<-start
			results <- attempt{c, store.RecordCall(ctx, c.ExecutionCall())}
		}()
	}
	close(start)
	winner, other := <-results, <-results
	if winner.err != nil {
		winner, other = other, winner
	}
	proxyOK(t, winner.err)
	if !errors.Is(other.err, persistence.ErrCallAlreadyRecorded) {
		t.Errorf("second stop registration: %v", other.err)
	}
	proxyOK(t, store.ValidateControlDispatch(ctx, winner.call))
	if backfill {
		// A stop attempted while offline must still be auditable. Backfilling
		// it cannot authorize either pending request to send another DELETE.
		prior := winner.call
		prior.RequestID = "offline-stop"
		proxyOK(t, store.RecordOutageCall(ctx, prior.ExecutionCall(), op.RecordedAt))
		for _, c := range []contract.ControlCall{prior, winner.call} {
			if !errors.Is(store.ValidateControlDispatch(ctx, c), persistence.ErrReceiptConflict) {
				t.Fatal("ambiguous stop history authorized another dispatch")
			}
		}
		proxyOK(t, store.RecordReceipt(ctx, contract.ReceiptFact{Call: prior.ExecutionCall(),
			ResultID: "returned", Delivery: contract.DispatchUnknown, ObservedAt: time.Now()}))
	}
	// Exit is now known but resources are not yet released. Only reads remain valid.
	proxyOK(t, store.RecordReceipt(ctx, contract.ReceiptFact{Call: check.ExecutionCall(), ResultID: "returned",
		ObservedAt: time.Now(), Delivery: contract.Dispatched, Snapshot: &contract.OperationSnapshot{
			RemoteStatus: "succeeded", Exited: true, CleanupPending: true}}))
	reply, err := router.Control(ctx, winner.call)
	if !errors.Is(err, persistence.ErrReceiptConflict) || reply.Delivery != contract.NotDispatched || calls.total.Load() != 0 {
		t.Fatalf("forwarded stale stop: delivery=%s err=%v requests=%d", reply.Delivery, err, calls.total.Load())
	}
	check.RequestID = "check-release"
	out, err := service.(*runtime.TrafficRuntime).Dispatch.Control(ctx, check)
	if err != nil || !out.Stored || out.Fact.Snapshot == nil || !out.Fact.Snapshot.Reclaimed || calls.total.Load() != 1 {
		t.Fatalf("release check: stored=%v err=%v requests=%d", out.Stored, err, calls.total.Load())
	}
}

func restartTask(t *testing.T, db *sql.DB, settings config.DatabaseSettings, ref planner.PlanRef, mode string) (http.Handler, *sql.DB) {
	ctx := t.Context()
	store := persistence.Runs{DB: db}
	op, step := seedInterruptedTask(t, db, ref, mode)
	binding, deadline := op.Binding, op.Deadline
	var err error
	if mode == "cancel-restart" {
		accepted, err := store.RequestCancellation(ctx, op.RunID, "cancel:restart", "user-stop", persistence.Cancellation{Reason: "console_user_stop"}, true)
		proxyOK(t, err)
		if !accepted.StopRequested {
			t.Fatal("cancellation was not accepted")
		}
	}
	// The process can die after recording a read, a stop, or an exit
	// with or without a confirmed release, before step completion.
	if mode == "terminal-restart" || mode == "accepted-stop-restart" || mode == "release-limit-restart" || mode == "cleanup-budget-restart" || mode == "timeout-restart" || mode == "stop-restart" || mode == "pending-restart" || mode == "released-restart" {
		check := contract.ControlCall{RequestID: "check", RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, OperationID: op.OperationID, Provider: op.Provider, Executor: op.Executor, Binding: binding, BindingDigest: op.BindingDigest, Action: contract.ActionInspect, Handle: op.OperationID, Deadline: deadline}
		if mode == "accepted-stop-restart" || mode == "stop-restart" {
			check.Action = contract.ActionStop
		}
		if mode == "accepted-stop-restart" {
			check.CleanupDeadline = check.Deadline
		}
		if mode == "accepted-stop-restart" || mode == "stop-restart" || mode == "timeout-restart" {
			check.WaitFailure = "task_wait_timeout"
		}
		if mode == "release-limit-restart" || mode == "cleanup-budget-restart" {
			check.WaitFailure = "task_wait_timeout"
			check.Deadline = time.Now().Add(500 * time.Millisecond)
			if mode == "release-limit-restart" {
				check.Deadline = time.Now().Add(1300 * time.Millisecond)
			}
			check.CleanupDeadline = check.Deadline
		}
		proxyOK(t, store.RecordCall(ctx, check.ExecutionCall()))
		if mode == "accepted-stop-restart" {
			proxyOK(t, store.RecordReceipt(ctx, contract.ReceiptFact{Call: check.ExecutionCall(), ResultID: "returned", Delivery: contract.Dispatched, ObservedAt: time.Now()}))
		}
		if mode == "cleanup-budget-restart" {
			time.Sleep(time.Until(check.CleanupDeadline))
		}
		if mode == "terminal-restart" || mode == "pending-restart" || mode == "released-restart" {
			released := mode == "released-restart"
			snapshot := &contract.OperationSnapshot{Exited: true, Reclaimed: released, CleanupPending: !released, RemoteStatus: "succeeded"}
			proxyOK(t, store.RecordReceipt(ctx, contract.ReceiptFact{Call: check.ExecutionCall(), ResultID: "returned", Delivery: contract.Dispatched, ObservedAt: time.Now(), Snapshot: snapshot}))
		}
	}
	if mode == "expired-restart" || mode == "released-restart" {
		time.Sleep(time.Until(deadline))
	}
	proxyOK(t, db.Close())
	var h http.Handler
	var reopened *sql.DB
	if mode == "tools-missing" {
		h, reopened, err = configureWithCatalog(ctx, settings, false, taskCatalog(t, "removed"))
	} else if mode == "tools-version-restart" {
		h, reopened, err = configureWithCatalog(ctx, settings, false, taskCatalog(t, "version-only"))
	} else if mode == "tools-restart" {
		h, reopened, err = configureWithCatalog(ctx, settings, false, taskCatalog(t, "tools-replaced"))
	} else {
		h, reopened, err = configureService(ctx, settings, false)
	}
	proxyOK(t, err)
	if reopened != nil {
		t.Cleanup(func() { reopened.Close() })
	}
	service := h.(*serviceWithShutdown)
	service.stop = sync.OnceFunc(service.stop)
	t.Cleanup(service.Shutdown)
	var status string
	proxyOK(t, reopened.QueryRowContext(ctx, "SELECT status FROM runs WHERE run_id='original-run'").Scan(&status))
	if mode == "bad-flag-restart" || mode == "terminal-restart" || mode == "release-stale-restart" || mode == "release-limit-restart" || mode == "cleanup-budget-restart" || mode == "observe-restart" || mode == "pending-restart" || mode == "stop-restart" || mode == "server-swap-restart" || missingOriginalTool(mode) {
		var snap struct {
			Released *time.Time `json:"slot_released_at"`
		}
		replayCall(t, h, "runs/original-run", "", nil, 200, &snap)
		if status != "needs_review" || snap.Released != nil {
			t.Fatalf("unresolved task must retain isolation, status=%s released=%v", status, snap.Released)
		}
		return h, reopened
	}
	if mode == "release-restart" || mode == "cancel-restart" || mode == "expired-restart" || mode == "released-restart" {
		wantStatus, wantReason := "failed", "task_wait_timeout"
		if mode == "cancel-restart" {
			wantStatus, wantReason = "cancelled", "run_cancelled"
		}
		if mode == "release-restart" || mode == "released-restart" {
			wantStatus, wantReason = "completed", ""
		}
		var reason string
		proxyOK(t, reopened.QueryRowContext(ctx, "SELECT coalesce(error_code,'') FROM step_runs WHERE run_id='original-run'").Scan(&reason))
		if status != wantStatus || reason != wantReason {
			t.Fatalf("restart run=%s step=%q want %s %q", status, reason, wantStatus, wantReason)
		}
		return h, reopened
	}
	if mode == "accepted-stop-restart" || mode == "timeout-restart" {
		var reason string
		proxyOK(t, reopened.QueryRowContext(ctx, "SELECT coalesce(error_code,'') FROM step_runs WHERE run_id='original-run'").Scan(&reason))
		if reason != "task_wait_timeout" {
			t.Fatalf("lost original timeout: %s", reason)
		}
	}
	if status != "failed" {
		t.Fatal("unresolved restart", status)
	}
	if mode == "tools-restart" {
		checkToolEvents(t, h, "original-run", step.Binding.Provider)
	}
	return h, reopened
}

func TestHTTPTaskCrashChild(t *testing.T) {
	if os.Getenv("PG_V3_CRASH_CHILD") != "1" {
		t.Skip("invoked by server-kill")
	}
	var settings config.DatabaseSettings
	proxyOK(t, json.NewDecoder(os.Stdin).Decode(&settings))
	h, _ := replayService(t, settings)
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	step := map[string]any{"id": "work", "capability": capability.HTTPTaskRef, "target": "target", "parameters": map[string]int{"timeoutSeconds": 30}}
	replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": "task", "steps": []any{step}}, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	traced := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Traceparent", taskTrace)
		r.Header.Set("Tracestate", "test=first")
		h.ServeHTTP(w, r)
	})
	replayCall(t, traced, "runs", "test:kill", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, nil)
	time.Sleep(25 * time.Second)
	t.Fatal("expected process termination")
}

func killDuringHTTPStart(t *testing.T, settings config.DatabaseSettings, accepted <-chan struct{}) {
	raw, err := json.Marshal(settings)
	proxyOK(t, err)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHTTPTaskCrashChild$")
	cmd.Env = append(os.Environ(), "PG_V3_CRASH_CHILD=1")
	cmd.Stdin = bytes.NewReader(raw)
	var log bytes.Buffer
	cmd.Stdout = &log
	cmd.Stderr = &log
	proxyOK(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-accepted:
		proxyOK(t, cmd.Process.Kill())
		if <-done == nil {
			t.Fatal("child was not killed")
		}
	case err := <-done:
		t.Fatalf("early exit %v %s", err, log.String())
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("no remote start %s", log.String())
	}
	h, db, err := configureService(t.Context(), settings, false)
	proxyOK(t, err)
	defer db.Close()
	defer h.(*serviceWithShutdown).Shutdown()
	var status, handle string
	proxyOK(t, db.QueryRowContext(t.Context(), "SELECT r.status,a.external_handle #>> '{}' FROM runs r JOIN attempts a USING(run_id)").Scan(&status, &handle))
	if status != "failed" || handle != "assigned-42" {
		t.Fatalf("restart %s %s", status, handle)
	}
}

func taskCatalog(t *testing.T, mode string) func() (*catalog.Catalog, error) {
	t.Helper()
	return func() (*catalog.Catalog, error) {
		read := func(file string) string {
			b, err := os.ReadFile("../../catalog/" + file)
			proxyOK(t, err)
			return string(b)
		}
		c := read("capabilities/http-task-v1.yaml")
		original := read("providers/http-task-v1.yaml")
		alt := strings.Replace(original, "metadata: {id: http-task, version: v1}", "metadata: {id: alternative, version: v2}", 1)
		if mode == "version-only" {
			original = strings.Replace(original, "metadata: {id: http-task, version: v1}", "metadata: {id: http-task, version: v2}", 1)
			c = strings.Replace(c, "defaultProvider: {id: http-task, version: v1}", "defaultProvider: {id: http-task, version: v2}", 1)
		}
		if mode == "tools-unique" || mode == "tools-ambiguous" {
			c = strings.Replace(c, "  defaultProvider: {id: http-task, version: v1}", "", 1)
		}
		// Old starts are disabled and the catalog is re-serialized. A
		// permutation of the same operations must retain the old handle.
		if mode == "tools-replaced" {
			original = strings.Replace(original, "[start, inspect, stop]", "[stop, start, inspect]", 1)
		}
		if mode == "removed" || mode == "tools-replaced" {
			c = strings.Replace(c, "defaultProvider: {id: http-task, version: v1}", "defaultProvider: {id: alternative, version: v2}", 1)
		}
		if mode == "tools-replaced" || mode == "tools-retired" || mode == "tools-disabled" || mode == "tools-unique" {
			original += "\n  startupDisabledReason: control only\n"
		}
		files := fstest.MapFS{
			"capabilities/task.yaml": &fstest.MapFile{Data: []byte(c)},
			"providers/first.yaml":   &fstest.MapFile{Data: []byte(original)},
			"providers/second.yaml":  &fstest.MapFile{Data: []byte(alt)},
		}
		if mode == "removed" {
			delete(files, "providers/first.yaml")
		}
		return catalog.Load(files, catalog.Registry{Adapters: []string{"http-task"}, Providers: []string{"http-task"}, Executors: []string{"task-http"}})
	}
}

func checkToolEvents(t *testing.T, h http.Handler, run string, want contract.Ref) {
	t.Helper()
	var snapshot struct {
		Version string `json:"event_stream_version"`
	}
	path := "runs/" + run
	replayCall(t, h, path, "", nil, 200, &snapshot)
	var page struct {
		Events []struct {
			Kind string
			Tool contract.Ref
		}
	}
	replayCall(t, h, path+"/events?after_seq=0&event_stream_version="+snapshot.Version, "", nil, 200, &page)
	counts := map[string]int{}
	for _, e := range page.Events {
		if e.Kind == "execution_call_recorded" || e.Kind == "execution_receipt_recorded" {
			if e.Tool != want {
				t.Fatalf("wrong tool in %s: %+v", e.Kind, e.Tool)
			}
			counts[e.Kind]++
		}
	}
	if counts["execution_call_recorded"] < 2 || counts["execution_receipt_recorded"] < 2 {
		t.Fatal(counts)
	}
}

func reviewOriginalTask(t *testing.T, h http.Handler, db *sql.DB, runID string) persistence.ReviewResult {
	t.Helper()
	return reviewTaskWithKey(t, h, db, runID, "test:review")
}

func reviewTaskWithKey(t *testing.T, h http.Handler, db *sql.DB, runID, key string) persistence.ReviewResult {
	t.Helper()
	var input persistence.ReviewRequest
	proxyOK(t, db.QueryRow("SELECT a.operation_id,max(e.seq) FROM attempts a JOIN run_events e USING(run_id,step_key,attempt_id) WHERE e.kind='execution_receipt_recorded' AND a.run_id=$1 GROUP BY a.operation_id", runID).Scan(&input.Operation, &input.Seq))
	var accepted, actual persistence.ReviewResult
	path := "runs/" + runID
	replayCall(t, h, path+"/reconcile", key, input, 202, &accepted)
	// Follow the deadline returned at acceptance. Polls never grant more time.
	for time.Now().Before(accepted.Deadline) {
		replayCall(t, h, path+"/reconciliations/"+accepted.ID, "", nil, 200, &actual)
		if actual.ID != accepted.ID || actual.Operation != input.Operation || !actual.Deadline.Equal(accepted.Deadline) {
			t.Fatal("review identity or deadline changed")
		}
		if actual.State != "pending" {
			return actual
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("review %s did not complete by %s", accepted.ID, accepted.Deadline)
	return actual
}
