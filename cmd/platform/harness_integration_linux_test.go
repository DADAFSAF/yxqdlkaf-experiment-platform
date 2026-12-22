package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// delayedHarness acknowledges cancellation before returning trustworthy exit evidence.
type delayedHarness struct {
	started, stops atomic.Int32
	confirmed      atomic.Bool
	terminalStatus string
	ambiguous      bool
}

const remoteTaskID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func (d *delayedHarness) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const task = "/v1/tasks/" + remoteTaskID
	w.Header().Set("Content-Type", "application/json")
	reply := map[string]any{"run_id": remoteTaskID, "status": "running"}
	switch r.Method + " " + r.URL.Path {
	case "POST /v1/tasks":
		d.started.Add(1)
		w.WriteHeader(http.StatusAccepted)
	case "POST " + task + "/cancel":
		d.stops.Add(1)
		reply["status"] = "cancel_requested"
		w.WriteHeader(http.StatusAccepted)
	case "GET " + task:
		if d.stops.Load() > 0 {
			reply["status"] = d.terminalStatus
			result := map[string]any{"remote_execution_state": "confirmed", "worker_exit_confirmed": "false"}
			if d.confirmed.Load() {
				result["worker_exit_confirmed"] = true
			}
			reply["result"] = result
			if d.ambiguous && !d.confirmed.Load() {
				reply["result"] = json.RawMessage(`{"worker_exit_confirmed":false,"worker_exit_confirmed":true,"remote_execution_state":"confirmed"}`)
			}
		}
	default:
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(reply)
}

func freezeHarnessTask(t *testing.T, h http.Handler) planner.PlanRef {
	t.Helper()
	step := map[string]any{"id": "check", "target": "fixture", "capability": contract.Ref{ID: "agent.harness.task", Version: "v1"}, "parameters": map[string]int{"timeoutSeconds": 2}}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": "timeout", "steps": []any{step}}, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	return plan
}

func launchHarnessTimeout(t *testing.T, h http.Handler) string {
	t.Helper()
	plan := freezeHarnessTask(t, h)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", "test:harness-timeout", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	return "runs/" + run.ID
}

func TestHarnessEndDecisionBeforeCleanup(t *testing.T) {
	for _, manual := range []bool{false, true} {
		reason := "harness_wait_deadline_exceeded"
		if manual {
			reason = "run_cancelled"
		}
		t.Run(reason, func(t *testing.T) {
			upstream := &delayedHarness{terminalStatus: "cancelled"}
			var observed atomic.Int32
			// Keep the task running after stop acknowledgement until the test releases it.
			settings := harnessTestSettings(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					observed.CompareAndSwap(0, 1)
				}
				if r.Method == http.MethodGet && upstream.stops.Load() > 0 && !upstream.confirmed.Load() {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]string{"run_id": remoteTaskID, "status": "running"})
					return
				}
				upstream.ServeHTTP(w, r)
			}))
			h, _ := replayService(t, settings)
			path := launchHarnessTimeout(t, h)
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

func TestHarnessTimeoutRetainsIsolation(t *testing.T) {
	t.Run("live", func(t *testing.T) { verifyHarnessTimeout(t, false, "cancelled", false) })
	t.Run("restart", func(t *testing.T) { verifyHarnessTimeout(t, true, "cancelled", false) })
	t.Run("duplicate_exit", func(t *testing.T) { verifyHarnessTimeout(t, true, "cancelled", true) })
	t.Run("late_success", func(t *testing.T) { verifyHarnessTimeout(t, true, "succeeded", false) })
}

func verifyHarnessTimeout(t *testing.T, restart bool, remoteStatus string, ambiguous bool) {
	upstream := &delayedHarness{terminalStatus: remoteStatus, ambiguous: ambiguous}
	settings := harnessTestSettings(t, upstream)
	var path string
	var current *sql.DB
	start := func(t *testing.T) http.Handler {
		h, db := replayService(t, settings)
		current = db
		path = launchHarnessTimeout(t, h)
		waitForCleanupPending(t, h, path, remoteStatus)
		return h
	}
	var h http.Handler
	if restart {
		// Close the first service and its database pool while the upstream is still pending.
		if !t.Run("before", func(t *testing.T) { start(t) }) {
			return
		}
		handler, db, err := configureService(t.Context(), settings, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		t.Cleanup(handler.(*serviceWithShutdown).Shutdown)
		h = handler
		current = db
	} else {
		h = start(t)
	}
	var pending struct {
		Reason string `json:"outcome_reason"`
		Stop   bool   `json:"stop_requested"`
	}
	replayCall(t, h, path, "", nil, 200, &pending)
	if pending.Reason != "harness_wait_deadline_exceeded" || pending.Stop {
		t.Fatalf("lost original decision before release: %+v", pending)
	}
	replayCall(t, h, path+"/report", "", nil, 409, nil)
	upstream.confirmed.Store(true)
	verifyTimeoutReport(t, h, path, remoteStatus)
	if remoteStatus == "succeeded" {
		verifyLateRecords(t, h, current, path)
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
		if r.RunStatus != "failed" || r.Reason != "harness_wait_deadline_exceeded" || len(r.Remote) != 1 || r.Remote[0].TaskID != remoteTaskID || r.Remote[0].Status != remoteStatus {
			t.Fatalf("unexpected timeout outcome: %s, %s, remote tasks %d", r.RunStatus, r.Reason, len(r.Remote))
		}
		remote := r.Remote[0]
		if remote.AttemptID == "" || remote.LocalStatus != "failed" || remote.LocalErrorCode != "harness_wait_deadline_exceeded" {
			t.Fatalf("remote observation lost its frozen local outcome: %+v", remote)
		}
		var run struct {
			Steps []struct {
				Code string `json:"error_code"`
			}
		}
		replayCall(t, h, path, "", nil, 200, &run)
		if len(run.Steps) != 1 || run.Steps[0].Code != "harness_wait_deadline_exceeded" {
			t.Fatalf("cleanup obscured the original timeout: %+v", run.Steps)
		}
		if remoteStatus == "succeeded" {
			replayCall(t, h, path+"/reevaluate", "verify-original-attempt",
				map[string]string{"rule_version": evaluation.HarnessRule}, http.StatusAccepted, nil)
		}
		return
	}
	t.Fatal("report was not published after confirmed cleanup")
}

func harnessTestSettings(t *testing.T, upstream http.Handler) config.DatabaseSettings {
	dsn := replayDatabase(t)
	t.Helper()
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(strings.Repeat("x", 40)), 0600); err != nil {
		t.Fatal(err)
	}
	loc := config.Registration{Authority: "infra", ID: "fixture", Revision: "one"}
	preview := config.PreviewSettings{Location: loc, Harness: &config.HarnessSettings{
		Registration: loc, BaseURL: server.URL, TokenFile: token, Targets: []config.HarnessTarget{{Registration: loc, ProjectID: "shop", ProfileRef: "fixture"}},
	}}
	return config.DatabaseSettings{StateDir: testDeployment(t), URL: dsn, Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, preview)}
}
