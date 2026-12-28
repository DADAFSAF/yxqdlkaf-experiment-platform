package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func releaseReady(mode string, n int32) bool {
	switch mode {
	case "release-stale-restart", "release-restart":
		return n > 1
	case "stop-release-restart":
		return n > 3
	case "release-limit-restart":
		return false
	default:
		return true
	}
}

func verifyReleaseRecovery(t *testing.T, db *sql.DB, mode string, reads, stops, unexpected int32) {
	t.Helper()
	var budgets int
	var exceeded bool
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT count(DISTINCT (payload#>>'{call,cleanup_deadline}')::timestamptz),
 COALESCE(bool_or((payload#>>'{call,deadline}')::timestamptz > (payload#>>'{call,cleanup_deadline}')::timestamptz OR payload#>>'{call,cleanup_deadline}' IS NULL),false)
 FROM run_events WHERE run_id='original-run' AND kind='execution_call_recorded' AND payload#>>'{call,action}' IN ('inspect','stop')`).Scan(&budgets, &exceeded))
	wantReads := int32(2)
	var wantStops int32
	if mode == "stop-release-restart" {
		wantStops = 1
		wantReads = 4
	}
	if unexpected != 0 || stops != wantStops || reads < wantReads || (mode != "release-limit-restart" && reads != wantReads) || budgets != 1 || exceeded {
		t.Fatalf("recovery %s reads=%d stops=%d unexpected=%d budgets=%d exceeded=%v", mode, reads, stops, unexpected, budgets, exceeded)
	}
}

func verifyInterruptedInspection(t *testing.T, db *sql.DB, run string) {
	t.Helper()
	var missing, interrupted int
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE r.seq IS NULL),
 count(*) FILTER (WHERE r.payload#>>'{fact,error_code}' IN ('deadline_exceeded','canceled'))
 FROM run_events c LEFT JOIN run_events r ON r.run_id=c.run_id AND r.attempt_id=c.attempt_id AND r.internal_request_id=c.internal_request_id
 AND r.kind='execution_receipt_recorded' AND r.payload#>'{fact,call}'=c.payload->'call'
 WHERE c.run_id=$1 AND c.kind='execution_call_recorded' AND c.payload#>>'{call,action}'='inspect'`, run).Scan(&missing, &interrupted))
	if missing != 0 || interrupted != 1 {
		t.Fatalf("interrupted inspection missing=%d interrupted=%d", missing, interrupted)
	}
}

func verifyPendingStop(t *testing.T, h http.Handler, db *sql.DB, run, version string) {
	t.Helper()
	path := "/api/v3/runs/" + run + "/cancel"
	key := "console-stop:" + version
	type response struct {
		idx   int
		reply *httptest.ResponseRecorder
	}
	results := make(chan response, 4)
	start := make(chan struct{})
	for i := range 4 {
		go func() {
			<-start
			reason, k := "console_user_stop", key
			if i == 2 {
				k = "api-stop:" + run
			}
			if i == 3 {
				reason = "changed"
			}
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"reason":"`+reason+`"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", k)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			results <- response{i, w}
		}()
	}
	close(start)
	var cancel [3]persistence.CancelResult
	for range 4 {
		result := <-results
		if result.idx == 3 {
			if result.reply.Code != 409 {
				t.Fatalf("conflicting stop returned %d", result.reply.Code)
			}
			continue
		}
		c := &cancel[result.idx]
		if result.reply.Code != 202 || json.Unmarshal(result.reply.Body.Bytes(), c) != nil || c.RunID != run || c.RequestID == "" || c.StopIntentID == "" || !c.StopRequested {
			t.Fatalf("unconfirmed stop %d: %s", result.reply.Code, result.reply.Body.String())
		}
	}
	if cancel[0].RequestID != cancel[1].RequestID || cancel[0].RequestID == cancel[2].RequestID || cancel[0].StopIntentID != cancel[1].StopIntentID || cancel[0].StopIntentID != cancel[2].StopIntentID {
		t.Fatal("cancellations lost their original identities")
	}
	var intents int
	var released bool
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='run_stop_requested'),slot_released_at IS NOT NULL FROM runs WHERE run_id=$1`, run).Scan(&intents, &released))
	if intents != 1 || released {
		t.Fatalf("pending stop intents=%d released=%v", intents, released)
	}
}
