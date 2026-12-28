package main

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestRemoteTaskManualReviewAfterRestart(t *testing.T) {
	upstream := &delayedTask{}
	var reads atomic.Int32
	var available, finished atomic.Bool
	settings := remoteTestSettings(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			upstream.ServeHTTP(w, r)
			return
		}
		reads.Add(1)
		if r.URL.Path != "/v1/tasks/"+remoteTaskID || !available.Load() {
			http.NotFound(w, r)
			return
		}
		status := "running"
		if finished.Load() {
			status = "succeeded"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"job": remoteTaskID, "request": upstream.request.Load(), "status": status, "released": finished.Load()})
	}))
	var path string
	var next persistence.Submission
	if !t.Run("initial_query_failed", func(t *testing.T) {
		h, db := replayService(t, settings)
		path = launchRemoteTimeout(t, h)
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			var status string
			if err := db.QueryRow("SELECT status,plan_id,digest FROM runs JOIN plans USING(plan_id)").Scan(&status, &next.PlanID, &next.PlanDigest); err != nil {
				t.Fatal(err)
			}
			if status == "needs_review" {
				return
			}
		}
		t.Fatal("failed lookup did not isolate run")
	}) {
		return
	}
	before := reads.Load()
	if before == 0 {
		t.Fatal("no automatic inspections")
	}
	available.Store(true)
	h, db, err := configureService(t.Context(), settings, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer h.(*serviceWithShutdown).Shutdown()
	if reads.Load() != before {
		t.Fatalf("unexpected inspection on restart %d", reads.Load())
	}

	review := func(key, want string, expectedReads int32) {
		t.Helper()
		var input persistence.ReviewRequest
		if err := db.QueryRow(`SELECT a.operation_id,max(e.seq) FROM attempts a JOIN run_events e USING(run_id,step_key,attempt_id)
    WHERE e.kind='execution_receipt_recorded' GROUP BY a.operation_id`).Scan(&input.Operation, &input.Seq); err != nil {
			t.Fatal(err)
		}
		var accepted, actual persistence.ReviewResult
		replayCall(t, h, path+"/reconcile", key, input, 202, &accepted)
		for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			replayCall(t, h, path+"/reconciliations/"+accepted.ID, "", nil, 200, &actual)
			if actual.State != "pending" {
				break
			}
		}
		if actual.State != want || actual.ID != accepted.ID || reads.Load() != expectedReads {
			t.Fatalf("review %+v, reads %d", actual, reads.Load())
		}
		var repeat persistence.ReviewResult
		replayCall(t, h, path+"/reconcile", key, input, 202, &repeat)
		if repeat.ID != accepted.ID || repeat.State != want || reads.Load() != expectedReads {
			t.Fatalf("repeat changed original review: %+v", repeat)
		}
	}
	review("check-running", "needs_review", before+1)
	replayCall(t, h, "runs", "test:next", next, 503, nil)
	finished.Store(true)
	review("check-completed", "confirmed", before+2)
	if upstream.started.Load() != 1 || upstream.stops.Load() != 0 {
		t.Fatalf("starts=%d stops=%d", upstream.started.Load(), upstream.stops.Load())
	}
	replayCall(t, h, "runs", "test:next", next, 202, nil)
}
