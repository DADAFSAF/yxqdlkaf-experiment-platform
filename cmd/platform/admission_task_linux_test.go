package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type admissionCalls struct {
	total, starts  atomic.Int32
	onStop         func(string)
	running        func(string) bool
	hold           atomic.Bool
	loseStartReply bool
}

func admissionTask(t *testing.T, calls *admissionCalls, phase string) config.HTTPTask {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.total.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("missing credential")
			w.WriteHeader(401)
			return
		}
		switch r.Method {
		case http.MethodPost:
			var body struct{ Request string }
			if r.URL.Path != "/jobs" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Request == "" || body.Request != r.Header.Get("Idempotency-Key") {
				t.Error("invalid start")
				w.WriteHeader(400)
				return
			}
			calls.starts.Add(1)
			if calls.loseStartReply {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Errorf("disconnect after acceptance: %v", err)
					return
				}
				_ = conn.Close()
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"job": body.Request, "request": body.Request})
		case http.MethodGet:
			id, ok := strings.CutPrefix(r.URL.Path, "/jobs/")
			if !ok || id == "" {
				t.Error("invalid inspection")
				w.WriteHeader(400)
				return
			}
			if calls.hold.Load() || (calls.running != nil && calls.running(id)) {
				json.NewEncoder(w).Encode(map[string]any{"job": id, "request": id, "phase": "BUSY", "released": false})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"job": id, "request": id, "phase": phase, "released": true})
		case http.MethodDelete:
			if calls.onStop == nil {
				t.Errorf("unexpected DELETE %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			id := strings.TrimPrefix(r.URL.Path, "/jobs/")
			calls.onStop(id)
			json.NewEncoder(w).Encode(map[string]string{"job": id, "request": id})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	task := config.HTTPTask{Registration: config.Registration{Authority: "test", ID: "fixture", Revision: "1"}, ProjectID: "shop", Origin: server.URL, CredentialEnv: "PG_TASK_TOKEN_TEST",
		Start: "/jobs", Inspect: "/jobs/{handle}", Stop: "/jobs/{handle}", StopMethod: "DELETE", RequestKey: "request", TimeoutKey: "ttl", Handle: "job", Status: "phase", Released: "released",
		States: map[string]string{"OK": "succeeded", "BUSY": "running", "FAIL": "failed", "STOP": "cancelled"}}
	t.Setenv(task.CredentialEnv, "test-only")
	return task
}

func admissionTaskSettings(t *testing.T, calls *admissionCalls) config.DatabaseSettings {
	t.Helper()
	task := admissionTask(t, calls, "OK")
	return config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, config.PreviewSettings{HTTPTasks: []config.HTTPTask{task}})}
}

func freezeAdmissionTask(t *testing.T, h http.Handler) planner.PlanRef {
	t.Helper()
	return freezeAdmissionTarget(t, h, "fixture")
}

func freezeAdmissionTarget(t *testing.T, h http.Handler, target string) planner.PlanRef {
	t.Helper()
	return freezeTaskWithTimeout(t, h, target, 2)
}
func freezeTaskWithTimeout(t *testing.T, h http.Handler, target string, seconds int) planner.PlanRef {
	t.Helper()
	step := map[string]any{"id": "check", "target": target, "capability": capability.HTTPTaskRef, "parameters": map[string]int{"timeoutSeconds": seconds}}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": "admission", "steps": []any{step}}, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	return plan
}
