package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// Keep the production recording tool, listener, process group and database.
// Only the HTTP task and the upstream endpoint are loopback fixtures.
func captureTaskFixture(t *testing.T, hits, starts *atomic.Int32, fail *atomic.Bool) (http.Handler, *sql.DB) {
	t.Helper()
	tool, group := os.Getenv("PG_V3_TEST_MITMDUMP"), os.Getenv("PG_V3_TEST_CGROUP")
	if tool == "" || group == "" {
		t.Skip("requires mitmdump and a delegated cgroup")
	}
	data, err := os.ReadFile(tool)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)

	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sample" || r.Method != "GET" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(endpoint.Close)
	settings := replaySettings(t, endpoint.URL+"/sample", hex.EncodeToString(digest[:]))
	cfg, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Targets[0].RecordingReadiness = contract.CaptureOpenV1
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()

	task := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost:
			starts.Add(1)
			id := r.Header.Get("Idempotency-Key")
			req, e := http.NewRequestWithContext(r.Context(), "GET", "http://"+addr+"/sample", nil)
			if e != nil {
				t.Error(e)
				w.WriteHeader(500)
				return
			}
			res, e := http.DefaultClient.Do(req)
			if e != nil {
				t.Error(e)
				w.WriteHeader(500)
				return
			}
			res.Body.Close()
			if res.StatusCode != 204 {
				t.Errorf("sample request status %d", res.StatusCode)
			}
			json.NewEncoder(w).Encode(map[string]string{"job": id})
		case http.MethodGet:
			status := "OK"
			if fail.Load() {
				status = "FAIL"
			}
			json.NewEncoder(w).Encode(map[string]any{"job": strings.TrimPrefix(r.URL.Path, "/jobs/"), "phase": status, "released": true})
		default:
			t.Errorf("unexpected control %s", r.Method)
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(task.Close)
	cfg.HTTPTasks = []config.HTTPTask{{Registration: config.Registration{Authority: "test", ID: "fixture", Revision: "1"}, ProjectID: "shop", Origin: task.URL,
		Start: "/jobs", Inspect: "/jobs/{handle}", Stop: "/jobs/{handle}", StopMethod: "DELETE", RequestKey: "request", TimeoutKey: "ttl", Handle: "job", Status: "phase", Released: "released",
		States: map[string]string{"OK": "succeeded", "BUSY": "running", "FAIL": "failed", "STOP": "cancelled"}}}
	settings.PreviewBindingsPath = replayConfig(t, cfg)
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	settings.RecordingExecutionPath = replayConfig(t, config.RecordingExecutionSettings{Executable: tool, Workspace: workspace, CgroupRoot: group, ArtifactRoot: settings.ArtifactRoot, Listen: addr})
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return replayService(t, settings)
}

func TestCaptureTaskLifecycle(t *testing.T) {
	var hits, starts atomic.Int32
	var fail atomic.Bool
	h, db := captureTaskFixture(t, &hits, &starts, &fail)
	for _, tc := range []struct {
		name, gate    string
		fail, publish bool
	}{
		{"success", "after_success", false, true},
		{"failed_terminal", "after_terminal", true, true},
		{"failed_success", "after_success", true, false},
	} {
		if !t.Run(tc.name, func(t *testing.T) {
			fail.Store(tc.fail)
			hits.Store(0)
			starts.Store(0)
			capture := map[string]any{"id": "capture", "target": "shop", "capability": contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}, "parameters": map[string]int{"durationSeconds": 20}, "stop_after": map[string]string{"step": "task", "gate": tc.gate}}
			child := map[string]any{"id": "task", "target": "fixture", "capability": capability.HTTPTaskRef, "parameters": map[string]int{"timeoutSeconds": 8}, "dependencies": []map[string]string{{"step": "capture", "gate": "while_running"}}}
			var scene struct{ Configuration struct{ Ref contract.Ref } }
			replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": "overlap", "steps": []any{capture, child}}, 201, &scene)
			var plan planner.PlanRef
			replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
			var run struct {
				ID string `json:"run_id"`
			}
			replayCall(t, h, "runs", "test:"+tc.name, map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
			report := awaitReplay(t, h, run.ID)
			want := "completed"
			if tc.fail {
				want = "failed"
			}
			if hits.Load() != 1 || starts.Load() != 1 || report.RunStatus != want {
				t.Fatalf("hits=%d starts=%d run=%s reason=%s", hits.Load(), starts.Load(), report.RunStatus, report.Reason)
			}
			verifyCaptureLifecycle(t, db, run.ID, tc.publish)
		}) {
			return
		}
	}
}

func verifyCaptureLifecycle(t *testing.T, db *sql.DB, runID string, publish bool) {
	t.Helper()
	var released bool
	if err := db.QueryRowContext(t.Context(), "SELECT slot_released_at IS NOT NULL FROM runs WHERE run_id=$1", runID).Scan(&released); err != nil || !released {
		t.Fatalf("slot not released: %v", err)
	}
	var calls []string
	rows, err := db.QueryContext(t.Context(), `SELECT step_key,kind,payload FROM run_events WHERE run_id=$1 AND step_key IS NOT NULL ORDER BY seq`, runID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ready, started, finished, stopped, ack, reclaimed, published int
	type captureResult struct {
		Evidence string `json:"evidence_id"`
		Count    int    `json:"flow_count"`
		Reason   string `json:"stop_reason"`
		Failure  string `json:"failure_code"`
	}
	var sample captureResult
	for rows.Next() {
		var step, kind string
		var body []byte
		if err := rows.Scan(&step, &kind, &body); err != nil {
			t.Fatal(err)
		}
		var event struct {
			Call   contract.ExecutionCall
			Fact   contract.ReceiptFact
			Result captureResult
		}
		if err := json.Unmarshal(body, &event); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, step+"/"+kind+"/"+string(event.Call.Action))
		switch {
		case step == "capture" && kind == "step_ready":
			ready = len(calls)
		case step == "task" && kind == "start_intent_recorded":
			started = len(calls)
		case step == "task" && kind == "step_finished":
			finished = len(calls)
		case step == "capture" && kind == "execution_call_recorded" && event.Call.NormalStop:
			if stopped != 0 || event.Call.Action != contract.ActionStop {
				t.Fatal("invalid cooperative stop")
			}
			stopped = len(calls)
		case step == "capture" && kind == "execution_receipt_recorded":
			if event.Fact.Call.NormalStop && event.Fact.Delivery == contract.Dispatched && event.Fact.ErrorCode == "" {
				ack = len(calls)
			}
			if snap := event.Fact.Snapshot; snap != nil && snap.Exited && snap.Reclaimed {
				reclaimed = len(calls)
			}
		case step == "capture" && kind == "step_finished":
			published = len(calls)
			sample = event.Result
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	if ready == 0 || started <= ready || finished <= started || reclaimed <= finished || published <= reclaimed {
		t.Fatalf("invalid lifecycle order: %v", calls)
	}
	if publish {
		if stopped <= finished || ack <= stopped || reclaimed <= ack || sample.Evidence == "" || sample.Count != 1 || sample.Reason != "stop_after" || sample.Failure != "" {
			t.Fatalf("missing planned stop or output: %v result=%+v", calls, sample)
		}
	} else if stopped != 0 || ack != 0 || sample.Evidence != "" || sample.Failure == "" {
		t.Fatalf("failed prerequisite must not publish: %v result=%+v", calls, sample)
	}
}
