package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

// Verify a late observation through normal receipt ingestion and the public
// reassessment route. Only the isolated test database is altered here.
func verifyLateRecords(t *testing.T, h http.Handler, db *sql.DB, path string) {
	t.Helper()
	run := strings.TrimPrefix(path, "runs/")
	ctx := t.Context()
	var raw []byte
	if err := db.QueryRowContext(ctx, `SELECT payload->'fact' FROM run_events
      WHERE run_id=$1 AND kind='execution_receipt_recorded' AND payload#>>'{fact,call,action}'='inspect'
      AND payload#>>'{fact,snapshot,Reclaimed}'='true' ORDER BY seq DESC LIMIT 1`, run).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var fact contract.ReceiptFact
	if err := json.Unmarshal(raw, &fact); err != nil {
		t.Fatal(err)
	}
	fact.ResultID = "late-inspect"
	fact.ObservedAt = time.Now()
	fact.Snapshot.RemoteFacts = &contract.RemoteFacts{Records: &contract.RecordEvidence{Status: "invalid_format"}}
	if err := (persistence.Runs{DB: db}).RecordReceipt(ctx, fact); err != nil {
		t.Fatal(err)
	}
	setOperation := func(id string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{fact,call,operation_id}',to_jsonb($2::text))
        WHERE run_id=$1 AND result_id='late-inspect'`, run, id); err != nil {
			t.Fatal(err)
		}
	}
	check := func(key string, want bool) string {
		t.Helper()
		var job persistence.EvaluationView
		body, err := json.Marshal(map[string]string{"rule_version": evaluation.HarnessRule})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v3/"+path+"/reevaluate", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if (w.Code != http.StatusAccepted && w.Code != http.StatusOK) || json.Unmarshal(w.Body.Bytes(), &job) != nil || job.RunID != run {
			t.Fatalf("unexpected reassessment %d %s", w.Code, w.Body.String())
		}
		var status string
		if err := db.QueryRowContext(ctx, `SELECT COALESCE(fixed_inputs#>>'{remote_tasks,0,facts,records,status}','')
        FROM evaluations WHERE evaluation_id=$1 AND run_id=$2`, job.ID, run).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if (status == "invalid_format") != want {
			t.Errorf("%s: late record status %q, want inclusion %t", key, status, want)
		}
		return job.ID
	}
	setOperation("wrong-op")
	first := check("late-mismatch", false)
	setOperation(fact.Call.OperationID)
	if check("late-mismatch", false) != first {
		t.Fatal("replayed request lost its original evaluation")
	}
	check("late-correct", true)
	check("verify-original-attempt", false)
}
