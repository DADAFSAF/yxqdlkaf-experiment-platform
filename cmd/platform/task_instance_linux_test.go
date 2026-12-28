package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Keep the operation, handle, URL and target revision identical while changing
// the serving instance. A convincing terminal body alone cannot prove release.
func TestRemoteTaskInstanceAfterTimeout(t *testing.T) {
	var job delayedTask
	var mode, firstNonce atomic.Value
	mode.Store("replacement")
	var reads, other atomic.Int32
	settings := remoteTestSettings(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := r.Header.Get("X-Task-Nonce")
		if r.Header.Get("If-Task-Instance") != "worker-A" || nonce == "" {
			other.Add(1)
			http.Error(w, "unexpected binding", 412)
			return
		}
		w.Header().Set("X-Task-Instance", "worker-A")
		w.Header().Set("X-Task-Nonce", nonce)
		if r.Method == "POST" && r.URL.Path == "/v1/tasks" {
			job.ServeHTTP(w, r)
			return
		}
		if r.Method != "GET" || r.URL.Path != "/v1/tasks/"+remoteTaskID {
			other.Add(1)
			http.NotFound(w, r)
			return
		}
		if reads.Add(1) == 1 {
			firstNonce.Store(nonce)
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
				t.Error("initial read did not time out")
			}
			return
		}
		reply := map[string]any{"request": job.request.Load(), "job": remoteTaskID, "status": "succeeded", "released": true}
		switch mode.Load().(string) {
		case "replacement":
			w.Header().Set("X-Task-Instance", "worker-B")
		case "stale":
			w.Header().Set("X-Task-Nonce", firstNonce.Load().(string))
		case "other-task":
			reply["job"] = "assigned-43"
		case "other-operation":
			reply["request"] = "another-request"
		case "original":
		default:
			t.Error("unexpected inspection")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	}))
	cfg, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
	proxyOK(t, err)
	cfg.HTTPTasks[0].InstanceID = "worker-A"
	settings.PreviewBindingsPath = replayConfig(t, cfg)
	h, db := replayService(t, settings)
	plan := freezeRemoteTask(t, h)
	id := concurrentTaskSubmission(t, h, plan)
	path := "runs/" + id
	held := func(db *sql.DB) bool {
		t.Helper()
		var isolated bool
		proxyOK(t, db.QueryRowContext(t.Context(), `SELECT status='needs_review' AND slot_released_at IS NULL
			AND EXISTS(SELECT FROM attempts WHERE run_id=$1 AND operation_id=$2 AND external_handle#>>'{}'=$3)
			FROM runs WHERE run_id=$1`, id, job.request.Load(), remoteTaskID).Scan(&isolated))
		return isolated
	}
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end) && !held(db); {
		time.Sleep(40 * time.Millisecond)
	}
	if !held(db) || reads.Load() < 2 || job.started.Load() != 1 || other.Load() != 0 {
		t.Fatalf("expected isolation after instance mismatch, reads=%d", reads.Load())
	}
	checkWaitEvidence(t, h, db, id)
	h.(*serviceWithShutdown).Shutdown()
	proxyOK(t, db.Close())

	// A new registration under the same target ID must not receive old work.
	before := reads.Load()
	changed := settings
	cfg.HTTPTasks[0].InstanceID = "worker-B"
	changed.PreviewBindingsPath = replayConfig(t, cfg)
	func() {
		wrong, store, err := configureService(t.Context(), changed, false)
		proxyOK(t, err)
		defer store.Close()
		defer wrong.(*serviceWithShutdown).Shutdown()
		review := reviewTaskWithKey(t, wrong, store, id, "test:drift")
		if review.State != "needs_review" || job.started.Load() != 1 || reads.Load() != before || other.Load() != 0 || !held(store) {
			t.Fatalf("changed binding reached target or released slot: %+v reads=%d other=%d", review, reads.Load(), other.Load())
		}
	}()

	// Restore A with the original tool restricted to control calls. New work
	// would select another default, but all old calls must retain their tool.
	restored, store, err := configureWithCatalog(t.Context(), settings, false, taskCatalog(t, "tools-replaced"))
	proxyOK(t, err)
	defer store.Close()
	defer restored.(*serviceWithShutdown).Shutdown()
	if concurrentTaskSubmission(t, restored, plan) != id {
		t.Fatal("same key did not recover the original run")
	}
	for _, response := range []string{"replacement", "stale", "other-task", "other-operation", "original"} {
		mode.Store(response)
		review := reviewTaskWithKey(t, restored, store, id, "test:"+response)
		before++
		if reads.Load() != before || job.started.Load() != 1 || other.Load() != 0 {
			t.Fatalf("%s: reads=%d starts=%d unexpected=%d", response, reads.Load(), job.started.Load(), other.Load())
		}
		if response == "original" {
			if review.State != "confirmed" {
				t.Fatalf("original not confirmed: %+v", review)
			}
			break
		}
		if review.State != "needs_review" || !held(store) {
			t.Fatalf("%s released original: %+v", response, review)
		}
		replayCall(t, restored, path+"/report", "", nil, 409, nil)
	}
	verifyTimeoutReport(t, restored, path, "succeeded")
	checkToolEvents(t, restored, id, contract.Ref{ID: "http-task", Version: "v1"})
	var released bool
	proxyOK(t, store.QueryRowContext(t.Context(), "SELECT slot_released_at IS NOT NULL FROM runs WHERE run_id=$1", id).Scan(&released))
	if !released {
		t.Fatal("verified original release left slot occupied")
	}
}
