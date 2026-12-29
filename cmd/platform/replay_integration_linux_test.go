package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

func TestUploadedFlowReplay(t *testing.T) {
	python, tool, group := os.Getenv("PROVING_GROUND_FLOW_PYTHON"), os.Getenv("PG_V3_TEST_MITMDUMP"), os.Getenv("PG_V3_TEST_CGROUP")
	if python == "" || tool == "" || group == "" {
		t.Skip("requires mitmproxy Python, mitmdump and a delegated cgroup")
	}
	var hits, status atomic.Int32
	blocked := make(chan struct{}, 1)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != "GET" || r.RequestURI != "/frozen" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected replay at %s %s", r.Method, r.RequestURI)
		}
		if status.Load() == 0 {
			select {
			case blocked <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-time.After(12 * time.Second):
			}
			return
		}
		w.WriteHeader(int(status.Load()))
	}))
	t.Cleanup(endpoint.Close)
	file, err := os.Open(tool)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.New()
	_, err = io.Copy(hash, file)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	settings := replaySettings(t, endpoint.URL+"/frozen", hex.EncodeToString(hash.Sum(nil)))
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	settings.RecordingExecutionPath = replayConfig(t, config.RecordingExecutionSettings{
		Executable: tool, Workspace: workspace, CgroupRoot: group, ArtifactRoot: settings.ArtifactRoot, Listen: "127.0.0.1:18089",
	})
	h, db := replayService(t, settings)
	raw, err := exec.CommandContext(t.Context(), python, "-I", "-c", `
import sys
from mitmproxy import connection, http, io
flow = http.HTTPFlow(connection.Client(peername=("127.0.0.1", 1), sockname=("127.0.0.1", 2)),connection.Server(address=None))
flow.request = http.Request.make("GET", "http://private.invalid/original",headers={"Cookie": "private=secret"})
flow.response = http.Response.make(204)
io.FlowWriter(sys.stdout.buffer).add(flow)
`).Output()
	if err != nil {
		t.Fatal(err)
	}
	var sample struct{ Ref contract.Ref }
	replayCall(t, h, "samples?project_id=shop", "sample", raw, 201, &sample)
	for i, tc := range []struct {
		name   string
		code   int32
		counts evaluation.ReplayCounts
		effect string
	}{
		{"matched", 204, evaluation.ReplayCounts{Matched: 1}, "passed"},
		{"changed", 200, evaluation.ReplayCounts{Mismatched: 1}, "failed"},
	} {
		status.Store(tc.code)
		plan := freezeReplay(t, h, "shop", sample.Ref, 201)
		body := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
		key := plan.Generation + ":" + tc.name
		var run, again struct {
			ID string `json:"run_id"`
		}
		replayCall(t, h, "runs", key, body, 202, &run)
		result := awaitReplay(t, h, run.ID)
		replayCall(t, h, "runs", key, body, 202, &again)
		if run.ID != again.ID || hits.Load() != int32(i+1) {
			t.Fatalf("unexpected repeated delivery, run %s retry %s hits %d", run.ID, again.ID, hits.Load())
		}
		checkReplayReport(t, h, run.ID, result, tc.counts, tc.effect, int(tc.code))
		var released int
		err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM artifact_uses u JOIN artifacts a USING(artifact_id)
WHERE u.run_id=$1 AND u.released_at IS NOT NULL AND a.file_id=$2 AND a.version=1`, run.ID, sample.Ref.ID).Scan(&released)
		if err != nil || released != 1 {
			t.Fatalf("sample use not released: %d %v", released, err)
		}
	}
	status.Store(0)
	verifyCancelReplay(t, h, db, sample.Ref, blocked)
	if hits.Load() != 3 {
		t.Fatalf("unexpected calls after cancellation: %d", hits.Load())
	}
}

func verifyCancelReplay(t *testing.T, h http.Handler, db *sql.DB, sample contract.Ref, blocked <-chan struct{}) {
	t.Helper()
	step := func(id string) map[string]any {
		return map[string]any{"id": id, "target": "shop", "capability": contract.Ref{ID: "traffic.http.replay", Version: "v1"}, "parameters": map[string]int{"maxEntries": 1, "timeoutSeconds": 20}, "inputs": map[string]any{"sample": map[string]any{"artifact": sample}}}
	}
	next := step("next")
	next["dependencies"] = []map[string]string{{"step": "slow", "gate": "after_terminal"}}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": "stop", "steps": []any{step("slow"), next}}, 201, &scene)
	var plan struct {
		ID     string `json:"plan_id"`
		Digest string
	}
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", "test:cancel", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	select {
	case <-blocked:
	case <-time.After(15 * time.Second):
		t.Fatal("replay did not reach test target")
	}
	path := "runs/" + run.ID
	var snapshot struct {
		Version string `json:"event_stream_version"`
	}
	replayCall(t, h, path, "", nil, 200, &snapshot)
	url := path + "/cancel?event_stream_version="
	key := "console-stop:" + snapshot.Version
	body := persistence.Cancellation{Reason: "console_user_stop"}
	replayCall(t, h, url+strings.Repeat("0", 64), key, body, 409, nil)
	replayCall(t, h, url+snapshot.Version+"&event_stream_version="+snapshot.Version, key, body, 400, nil)
	var accepted, again persistence.CancelResult
	replayCall(t, h, url+snapshot.Version, key, body, 202, &accepted)
	if !accepted.StopRequested || accepted.StopIntentID == "" {
		t.Fatal(accepted)
	}
	result := awaitReplay(t, h, run.ID)
	if result.RunStatus != "cancelled" {
		t.Fatal(result)
	}
	replayCall(t, h, url+snapshot.Version, key, body, 200, &again)
	if again.RequestID != accepted.RequestID || again.StopIntentID != accepted.StopIntentID || again.Status != "cancelled" {
		t.Fatal(again)
	}
	replayCall(t, h, url+snapshot.Version, key, persistence.Cancellation{Reason: "different"}, 409, nil)
	var valid bool
	err := db.QueryRowContext(t.Context(), `SELECT
(SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='run_stop_requested')=1 AND
(SELECT count(*) FROM attempts WHERE run_id=$1)=1 AND
EXISTS(SELECT 1 FROM attempts WHERE run_id=$1 AND status='reclaimed') AND
EXISTS(SELECT 1 FROM step_runs WHERE run_id=$1 AND step_key='next' AND status='skipped') AND
NOT EXISTS(SELECT 1 FROM artifact_uses WHERE run_id=$1 AND released_at IS NULL)`, run.ID).Scan(&valid)
	if err != nil || !valid {
		t.Fatalf("cancel event, attempt, successor or sample release incorrect: %v", err)
	}
}

func awaitReplay(t *testing.T, h http.Handler, id string) evaluation.Result {
	t.Helper()
	return awaitReplayReport(t, h, id, 30*time.Second)
}

func awaitReplayReport(t *testing.T, h http.Handler, id string, timeout time.Duration) evaluation.Result {
	t.Helper()
	until := time.Now().Add(timeout)
	for time.Now().Before(until) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v3/runs/"+id+"/report", nil))
		var report struct {
			Result evaluation.Result
			Code   string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if w.Code == 200 {
			return report.Result
		}
		if w.Code != 409 || report.Code != "report_pending" {
			t.Fatalf("report: %s", w.Body.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("no report for %s", id)
	return evaluation.Result{}
}

func checkReplayReport(t *testing.T, h http.Handler, id string, result evaluation.Result, want evaluation.ReplayCounts, effect string, code int) {
	t.Helper()
	if result.RunStatus != "completed" || result.Replay == nil || *result.Replay != want || len(result.Evidence) != 1 || result.Evidence[0].Status != "verified" {
		t.Fatalf("unexpected result: %+v", result)
	}
	dimensions := map[string]string{}
	for _, d := range result.Dimensions {
		dimensions[d.Name] = d.Status
	}
	if dimensions["effect"] != effect || dimensions["execution"] != "passed" || dimensions["cleanup"] != "passed" {
		t.Fatal(dimensions)
	}
	if result.Evidence[0].StepKey != "play" {
		t.Fatalf("report evidence lost its original step: %+v", result.Evidence[0])
	}
	var summary provider.ReplaySummary
	path := "runs/" + id + "/evidence/" + result.Evidence[0].ID + "/content?report_id=" + id + "-report&report_version="
	replayCall(t, h, path+"v2", "", nil, 404, nil)
	replayCall(t, h, path+"v1", "", nil, 200, &summary)
	if len(summary.Entries) != 1 || summary.Entries[0].Status != code || summary.Entries[0].ExpectedStatus != 204 {
		t.Fatalf("unexpected evidence: %+v", summary)
	}
}
