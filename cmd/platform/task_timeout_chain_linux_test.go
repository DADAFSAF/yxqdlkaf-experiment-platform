package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// Exercise receipt loss, a later inspect timeout and delayed cleanup in one Run.
// The remote fixture independently counts every write, including unexpected ones.
func TestRemoteTaskLostReplyThenTimeout(t *testing.T) {
	var starts, lookups, reads, unexpected atomic.Int32
	var operation atomic.Value
	var cleaned atomic.Bool
	var ledger atomic.Pointer[sql.DB]
	var nonces sync.Map
	const tokenName = "PG_TASK_TOKEN_CHAIN"
	t.Setenv(tokenName, "test-only")

	settings := remoteTestSettings(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		nonce := r.Header.Get("X-Task-Nonce")
		_, reused := nonces.LoadOrStore(nonce, true)
		if nonce == "" || reused || r.Header.Get("If-Task-Instance") != "worker-A" || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("missing or repeated task identity")
			http.Error(w, "identity", http.StatusBadRequest)
			return
		}
		w.Header().Set("X-Task-Nonce", nonce)
		w.Header().Set("X-Task-Instance", "worker-A")
		if r.Method == "POST" && r.URL.Path == "/v1/tasks" {
			var body struct {
				Request string
				TTL     int
			}
			if starts.Add(1) != 1 || json.NewDecoder(r.Body).Decode(&body) != nil || body.Request == "" || body.TTL != 2 || r.Header.Get("Idempotency-Key") != body.Request {
				http.Error(w, "unexpected start", http.StatusConflict)
				return
			}
			checkTaskBeforeWire(t, r, ledger.Load(), body.Request, "start", "")
			operation.Store(body.Request)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("disconnect after acceptance: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		key, _ := operation.Load().(string)
		reply := map[string]any{"job": remoteTaskID, "request": key}
		switch {
		case r.Method == "GET" && key != "" && r.URL.Path == "/by-key/"+key:
			checkTaskBeforeWire(t, r, ledger.Load(), key, "inspect", "lookup:"+key)
			lookups.Add(1)
		case r.Method == "GET" && lookups.Load() > 0 && r.URL.Path == "/v1/tasks/"+remoteTaskID:
			checkTaskBeforeWire(t, r, ledger.Load(), key, "inspect", remoteTaskID)
			switch reads.Add(1) {
			case 1:
				select {
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
					t.Error("inspect did not respect the local deadline")
				}
				return
			case 2:
				reply["status"] = "running"
			default:
				reply["status"] = "succeeded"
				reply["released"] = cleaned.Load()
			}
		default:
			unexpected.Add(1)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
	proxyOK(t, err)
	task := &preview.HTTPTasks[0]
	task.Stop, task.StopMethod = "", ""
	task.Readiness = contract.TaskRunningV1
	task.InstanceID, task.CredentialEnv = "worker-A", tokenName
	settings.PreviewBindingsPath = replayConfig(t, *preview)
	h, db := replayService(t, settings)
	ledger.Store(db)
	parent := map[string]any{"id": "parent", "target": "fixture", "capability": capability.HTTPTaskRef, "parameters": map[string]int{"timeoutSeconds": 2}}
	child := func(id, gate string) map[string]any {
		return map[string]any{"id": id, "target": "fixture", "capability": capability.HTTPTaskRef, "parameters": map[string]int{"timeoutSeconds": 2},
			"dependencies": []map[string]string{{"step": "parent", "gate": gate}}}
	}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": "lost reply", "steps": []any{parent, child("child", "after_success"), child("watch", "when_ready")}}, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	if starts.Load()+lookups.Load()+reads.Load()+unexpected.Load() != 0 {
		t.Fatal("preview contacted the target")
	}

	id := concurrentTaskSubmission(t, h, plan)
	path := "runs/" + id
	waitForCleanupPending(t, h, path, "succeeded")
	replayCall(t, h, path+"/report", "", nil, 409, nil)
	var held bool
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT slot_released_at IS NULL AND
        (SELECT count(*) FROM attempts WHERE run_id=$1)=1 FROM runs WHERE run_id=$1`, id).Scan(&held))
	if !held {
		t.Fatal("slot released or downstream started before cleanup")
	}
	cleaned.Store(true)
	report := awaitReplay(t, h, id)
	checkWaitEvidence(t, h, db, id)
	if report.RunStatus != "failed" || report.Reason != "task_wait_timeout" || len(report.Remote) != 1 {
		t.Fatalf("local timeout lost: status=%s reason=%s tasks=%d", report.RunStatus, report.Reason, len(report.Remote))
	}
	remote := report.Remote[0]
	if remote.OperationID != remoteTaskID || remote.Status != "succeeded" || remote.LocalErrorCode != "task_wait_timeout" {
		t.Fatalf("remote task and local outcome: %+v", remote)
	}
	var consistent bool
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT r.slot_released_at IS NOT NULL AND
        a.operation_id=$2 AND a.external_idem_key=$2 AND a.request_spec->'body'->>'request'=$2 AND
        a.external_handle #>> '{}'=$3 AND a.attempt_id=$4 AND
        (SELECT count(*) FROM step_runs WHERE run_id=$1 AND step_key IN ('child','watch') AND status='skipped')=2 AND
        NOT EXISTS(SELECT 1 FROM run_events WHERE run_id=$1 AND kind='step_ready') AND
        NOT EXISTS(SELECT 1 FROM attempts WHERE run_id=$1 AND step_key<>'parent')
        FROM runs r JOIN attempts a USING(run_id) WHERE r.run_id=$1 AND a.step_key='parent'`,
		id, operation.Load(), remoteTaskID, remote.AttemptID).Scan(&consistent))
	if !consistent || starts.Load() != 1 || lookups.Load() < 1 || reads.Load() < 4 || unexpected.Load() != 0 {
		t.Fatalf("consistent=%v starts=%d lookup=%d reads=%d unexpected=%d", consistent, starts.Load(), lookups.Load(), reads.Load(), unexpected.Load())
	}
}

// Read from a separate connection while the remote handler still owns the
// response. A post-run audit alone cannot detect a write made after sending.
func checkTaskBeforeWire(t *testing.T, r *http.Request, db *sql.DB, op, action, handle string) {
	t.Helper()
	var seq int64
	err := db.QueryRowContext(r.Context(), `
SELECT c.seq FROM attempts a
JOIN run_events i USING (run_id,step_key,attempt_id)
JOIN run_events c USING (run_id,step_key,attempt_id)
WHERE a.operation_id=$1 AND a.step_key='parent' AND a.external_idem_key=$1
 AND a.request_spec_digest IS NOT NULL AND a.request_spec->'body'->>'request'=$1
 AND a.request_spec=a.intent#>'{intent,payload}'
 AND i.kind='start_intent_recorded' AND i.payload->>'intent_digest'=a.intent_digest
 AND c.kind='execution_call_recorded' AND i.seq<c.seq
 AND c.payload#>>'{call,operation_id}'=$1 AND c.payload#>>'{call,action}'=$2
 AND COALESCE(c.payload#>>'{call,handle}','')=$3
 AND NOT EXISTS (SELECT FROM run_events e WHERE e.run_id=a.run_id
    AND e.internal_request_id=c.internal_request_id AND e.kind='execution_receipt_recorded')
 AND CASE WHEN $3=$4 THEN a.external_handle#>>'{}'=$4 AND EXISTS (
    SELECT FROM run_events h WHERE h.run_id=a.run_id AND h.attempt_id=a.attempt_id
    AND h.kind='execution_receipt_recorded' AND h.seq<c.seq
    AND h.payload#>>'{fact,snapshot,resolved_handle}'=$4)
 ELSE a.external_handle IS NULL END
 ORDER BY c.seq DESC LIMIT 1`, op, action, handle, remoteTaskID).Scan(&seq)
	if err != nil {
		t.Errorf("missing prior ledger proof at %s %s: %v", action, handle, err)
		return
	}
	t.Logf("remote received %s %s after event %d at %s", action, handle, seq, time.Now().UTC().Format(time.RFC3339Nano))
}
