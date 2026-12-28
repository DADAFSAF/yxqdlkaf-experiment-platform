package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// delayedTask keeps the original job alive across controller restarts.
// A stop acknowledgement never proves that this job has been reclaimed.
type delayedTask struct {
	started, stops, lookups atomic.Int32
	confirmed               atomic.Bool
	request                 atomic.Value
	terminalStatus          string
	ambiguous               bool
}

const remoteTaskID = "assigned-42"

func (d *delayedTask) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const task = "/v1/tasks/" + remoteTaskID
	w.Header().Set("Content-Type", "application/json")
	reply := map[string]any{"job": remoteTaskID, "status": "running"}
	switch r.Method + " " + r.URL.Path {
	case "POST /v1/tasks":
		var payload struct{ Request string }
		if json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Request == "" || r.Header.Get("Idempotency-Key") != payload.Request {
			http.Error(w, "missing original request", 400)
			return
		}
		d.request.Store(payload.Request)
		d.started.Add(1)
		w.WriteHeader(http.StatusAccepted)
	case "POST " + task + "/cancel":
		d.stops.Add(1)
		w.WriteHeader(http.StatusAccepted)
	case "GET " + task:
		if d.stops.Load() > 0 {
			reply["status"] = d.terminalStatus
			reply["released"] = d.confirmed.Load()
			if d.ambiguous && !d.confirmed.Load() {
				// Conflicting duplicate names must not count as a release.
				body, _ := json.Marshal(map[string]any{"request": d.request.Load(), "job": remoteTaskID, "status": d.terminalStatus})
				_, _ = w.Write(append(body[:len(body)-1], []byte(`,"released":false,"released":true}`)...))
				return
			}
		}
	default:
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/by-key/") && strings.TrimPrefix(r.URL.Path, "/by-key/") == d.request.Load() {
			d.lookups.Add(1)
		}
		http.NotFound(w, r)
		return
	}
	reply["request"] = d.request.Load()
	_ = json.NewEncoder(w).Encode(reply)
}

func freezeRemoteTask(t *testing.T, h http.Handler) planner.PlanRef {
	t.Helper()
	step := map[string]any{"id": "check", "target": "fixture", "capability": capability.HTTPTaskRef, "parameters": map[string]int{"timeoutSeconds": 2}}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": "timeout", "steps": []any{step}}, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	return plan
}

func launchRemoteTimeout(t *testing.T, h http.Handler) string {
	t.Helper()
	plan := freezeRemoteTask(t, h)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", "test:remote-timeout", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	return "runs/" + run.ID
}

func TestRemoteTaskEndDecisionBeforeCleanup(t *testing.T) {
	for _, manual := range []bool{false, true} {
		reason := "task_wait_timeout"
		if manual {
			reason = "run_cancelled"
		}
		t.Run(reason, func(t *testing.T) {
			upstream := &delayedTask{terminalStatus: "cancelled"}
			var observed atomic.Int32
			// Keep the task running after stop acknowledgement until the test releases it.
			settings := remoteTestSettings(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					observed.CompareAndSwap(0, 1)
				}
				if r.Method == http.MethodGet && upstream.stops.Load() > 0 && !upstream.confirmed.Load() {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"request": upstream.request.Load(), "job": remoteTaskID, "status": "running"})
					return
				}
				upstream.ServeHTTP(w, r)
			}))
			h, _ := replayService(t, settings)
			path := launchRemoteTimeout(t, h)
			wait := func(counter *atomic.Int32) {
				t.Helper()
				until := time.Now().Add(8 * time.Second)
				for counter.Load() == 0 && time.Now().Before(until) {
					time.Sleep(10 * time.Millisecond)
				}
				if counter.Load() != 1 {
					t.Fatalf("unexpected call count %d", counter.Load())
				}
			}
			wait(&observed)
			cancel := func(key string) {
				t.Helper()
				var result struct {
					Requested bool   `json:"stop_requested"`
					Intent    string `json:"stop_intent_id"`
				}
				replayCall(t, h, path+"/cancel", key, map[string]string{"reason": "user stop"}, 202, &result)
				if result.Requested != manual || (result.Intent != "") != manual {
					t.Errorf("wrong effective stop: %+v", result)
				}
			}
			if manual {
				cancel("first")
			}
			wait(&upstream.stops)
			cancel("late")
			cancel("late")
			var snapshot struct {
				Reason string `json:"outcome_reason"`
				Status string
			}
			replayCall(t, h, path, "", nil, 200, &snapshot)
			if snapshot.Reason != reason || snapshot.Status != "running" {
				t.Errorf("before cleanup: %+v", snapshot)
			}
			replayCall(t, h, path+"/report", "", nil, 409, nil)
			upstream.confirmed.Store(true)
			report := awaitReplay(t, h, strings.TrimPrefix(path, "runs/"))
			if report.Reason != reason || upstream.stops.Load() != 1 || upstream.started.Load() != 1 {
				t.Errorf("final reason %s starts %d stops %d", report.Reason, upstream.started.Load(), upstream.stops.Load())
			}
		})
	}
}

func TestRemoteTaskTimeoutRetainsIsolation(t *testing.T) {
	t.Run("live", func(t *testing.T) { verifyRemoteTimeout(t, false, "cancelled", false) })
	t.Run("restart", func(t *testing.T) { verifyRemoteTimeout(t, true, "cancelled", false) })
	t.Run("duplicate_exit", func(t *testing.T) { verifyRemoteTimeout(t, true, "cancelled", true) })
	t.Run("late_success", func(t *testing.T) { verifyRemoteTimeout(t, true, "succeeded", false) })
}

func verifyRemoteTimeout(t *testing.T, restart bool, remoteStatus string, ambiguous bool) {
	upstream := &delayedTask{terminalStatus: remoteStatus, ambiguous: ambiguous}
	settings := remoteTestSettings(t, upstream)
	h, db := replayService(t, settings)
	path := launchRemoteTimeout(t, h)
	if ambiguous {
		// The duplicate release field invalidates the entire observation.
		// It cannot create a pending-exit fact or a release fact.
		var rejected bool
		for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
			proxyOK(t, db.QueryRowContext(t.Context(), `SELECT EXISTS (
				SELECT 1 FROM run_events e JOIN runs r USING(run_id)
				WHERE e.kind='execution_receipt_recorded' AND e.payload#>>'{fact,call,action}'='inspect'
				AND e.payload#>>'{fact,delivery}'='unknown' AND e.payload#>>'{fact,snapshot}' IS NULL
				AND e.payload#>>'{fact,error_code}' IS NOT NULL AND r.slot_released_at IS NULL
				AND e.seq>(SELECT max(seq) FROM run_events WHERE kind='execution_call_recorded'
				AND payload#>>'{call,action}'='stop'))`).Scan(&rejected))
			if rejected {
				break
			}
		}
		if !rejected {
			t.Fatal("duplicate release flag was not rejected after stop")
		}
	} else {
		waitForCleanupPending(t, h, path, remoteStatus)
	}
	var pending struct {
		Reason string `json:"outcome_reason"`
		Stop   bool   `json:"stop_requested"`
	}
	replayCall(t, h, path, "", nil, 200, &pending)
	if pending.Reason != "task_wait_timeout" || pending.Stop {
		t.Fatalf("lost original decision before release: %+v", pending)
	}
	replayCall(t, h, path+"/report", "", nil, 409, nil)
	if restart {
		// Leave the original stop unconfirmed at shutdown. Only explicit
		// evidence may release this Run once it enters manual review.
		h.(*serviceWithShutdown).Shutdown()
		proxyOK(t, db.Close())
		handler, reopened, err := configureService(t.Context(), settings, false)
		proxyOK(t, err)
		defer reopened.Close()
		defer handler.(*serviceWithShutdown).Shutdown()
		h, db = handler, reopened
		var isolated bool
		proxyOK(t, reopened.QueryRow("SELECT status='needs_review' AND slot_released_at IS NULL FROM runs").Scan(&isolated))
		if !isolated {
			t.Fatal("pending cleanup lost its slot")
		}
		upstream.confirmed.Store(true)
		review := reviewOriginalTask(t, h, reopened, strings.TrimPrefix(path, "runs/"))
		if review.State != "confirmed" {
			t.Fatalf("release not confirmed: %+v", review)
		}
	} else {
		upstream.confirmed.Store(true)
	}
	verifyTimeoutReport(t, h, path, remoteStatus)
	if remoteStatus == "succeeded" {
		checkLateSuccessReport(t, h, db, path)
	}
	if upstream.started.Load() != 1 || upstream.stops.Load() != 1 {
		t.Fatalf("expected one submit and one stop, got %d and %d", upstream.started.Load(), upstream.stops.Load())
	}
}

func waitForCleanupPending(t *testing.T, h http.Handler, path, remoteStatus string) {
	t.Helper()
	for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		var run struct {
			Status  string
			Version string `json:"event_stream_version"`
		}
		replayCall(t, h, path, "", nil, 200, &run)
		var page struct {
			Events []struct {
				Pending bool   `json:"cleanup_pending"`
				Remote  string `json:"remote_status"`
			}
		}
		replayCall(t, h, path+"/events?after_seq=0&event_stream_version="+run.Version, "", nil, 200, &page)
		for _, e := range page.Events {
			if e.Pending && e.Remote == remoteStatus && run.Status == "running" {
				return
			}
		}
		if run.Status == "failed" || run.Status == "completed" || run.Status == "cancelled" {
			t.Fatalf("premature terminal state %s", run.Status)
		}
	}
	t.Fatal("remote cleanup was never observed pending")
}

func verifyTimeoutReport(t *testing.T, h http.Handler, path, remoteStatus string) {
	t.Helper()
	for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v3/"+path+"/report", nil))
		if w.Code == 409 {
			continue
		}
		var report struct{ Result evaluation.Result }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &report) != nil {
			t.Fatalf("invalid report, status %d", w.Code)
		}
		r := report.Result
		if r.RunStatus != "failed" || r.Reason != "task_wait_timeout" || len(r.Remote) != 1 || r.Remote[0].OperationID != remoteTaskID || r.Remote[0].TaskID != "" || r.Remote[0].Status != remoteStatus {
			t.Fatalf("unexpected timeout outcome: %s, %s, remote tasks %d", r.RunStatus, r.Reason, len(r.Remote))
		}
		remote := r.Remote[0]
		if remote.AttemptID == "" || remote.LocalStatus != "failed" || remote.LocalErrorCode != "task_wait_timeout" {
			t.Fatalf("remote observation lost its frozen local outcome: %+v", remote)
		}
		var run struct {
			Steps []struct {
				Code string `json:"error_code"`
			}
		}
		replayCall(t, h, path, "", nil, 200, &run)
		if len(run.Steps) != 1 || run.Steps[0].Code != "task_wait_timeout" {
			t.Fatalf("cleanup obscured the original timeout: %+v", run.Steps)
		}
		return
	}
	t.Fatal("report was not published after confirmed cleanup")
}

func remoteTestSettings(t *testing.T, upstream http.Handler) config.DatabaseSettings {
	dsn := replayDatabase(t)
	t.Helper()
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)
	task := config.HTTPTask{Registration: config.Registration{Authority: "test", ID: "fixture", Revision: "one"}, ProjectID: "shop", Origin: server.URL,
		Start: "/v1/tasks", Lookup: "/by-key/{operation}", Inspect: "/v1/tasks/{handle}", Stop: "/v1/tasks/{handle}/cancel", StopMethod: "POST",
		RequestKey: "request", TimeoutKey: "ttl", Handle: "job", Status: "status", Released: "released",
		States: map[string]string{"running": "running", "cancelled": "cancelled", "succeeded": "succeeded", "failed": "failed"}}
	preview := config.PreviewSettings{HTTPTasks: []config.HTTPTask{task}}
	return config.DatabaseSettings{StateDir: testDeployment(t), URL: dsn, Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, preview)}
}
