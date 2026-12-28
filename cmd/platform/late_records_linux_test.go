package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func checkLateSuccessReport(t *testing.T, h http.Handler, db *sql.DB, path string) {
	t.Helper()
	var first, original, updated persistence.ReportView
	replayCall(t, h, path+"/report?version=v1", "", nil, 200, &first)
	var accepted, duplicate persistence.EvaluationView
	body := map[string]string{"rule_version": evaluation.HTTPTaskRule}
	replayCall(t, h, path+"/reevaluate", "verify-original-attempt", body, 202, &accepted)
	waitEvaluation(t, db, accepted.ID, "completed")
	replayCall(t, h, path+"/reevaluate", "verify-original-attempt", body, 200, &duplicate)
	replayCall(t, h, path+"/report?version=v2", "", nil, 200, &updated)
	replayCall(t, h, path+"/report", "", nil, 200, &original)
	if !reflect.DeepEqual(first, original) || first.Version != "v1" || updated.Version != "v2" ||
		duplicate.ID != accepted.ID || duplicate.Version != updated.Version || updated.EvaluationID != accepted.ID ||
		updated.RunID != first.RunID || first.RunID != strings.TrimPrefix(path, "runs/") || updated.Rule != evaluation.HTTPTaskRule {
		t.Fatal("reassessment changed the initial report or lost its identity")
	}
	var before, after evaluation.Result
	proxyOK(t, json.Unmarshal(first.Body, &before))
	proxyOK(t, json.Unmarshal(updated.Body, &after))
	if after.RunStatus != "failed" || after.Reason != "task_wait_timeout" || !reflect.DeepEqual(before.Remote, after.Remote) {
		t.Fatal("late remote success replaced the local failure or the original task")
	}
}

// Model the initial snapshot of an archived task without enabling its
// retired provider. Keep production call and receipt digests intact.
func TestArchivedLateRecords(t *testing.T) {
	calls := new(admissionCalls)
	h, db := replayService(t, admissionTaskSettings(t, calls))
	plan := freezeAdmissionTask(t, h)
	_, err := db.ExecContext(t.Context(), `
CREATE FUNCTION archive_task_id() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE task jsonb := NEW.fixed_inputs #> '{remote_tasks,0}';
BEGIN
    IF task->>'task_id' IS NULL THEN RAISE EXCEPTION 'no original handle'; END IF;
    NEW.rule_version := 'harness-task-v1';
    NEW.fixed_inputs := jsonb_set(NEW.fixed_inputs, '{remote_tasks,0}',
        (task - 'task_id') || jsonb_build_object('harness_run_id', task->>'task_id'));
    RETURN NEW;
END $$;
CREATE TRIGGER archive_initial BEFORE INSERT ON evaluations
    FOR EACH ROW WHEN (NEW.initial) EXECUTE FUNCTION archive_task_id();`)
	proxyOK(t, err)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", plan.Generation+":archive", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	report := awaitReplay(t, h, run.ID)
	if len(report.Remote) != 1 || report.Remote[0].TaskID == "" || report.Remote[0].AttemptID == "" {
		t.Fatalf("missing archived identity %+v", report.Remote)
	}
	before := calls.total.Load()
	path := "runs/" + run.ID
	replayCall(t, h, path+"/reevaluate", "verify-original-attempt", map[string]string{"rule_version": evaluation.HarnessRule}, 202, nil)
	verifyLateRecords(t, h, db, path)
	if calls.total.Load() != before {
		t.Fatal("reassessment contacted the remote task")
	}
}

func TestLateRecordsAfterLostStartReply(t *testing.T) {
	calls := &admissionCalls{loseStartReply: true}
	h, db := replayService(t, admissionTaskSettings(t, calls))
	plan := freezeAdmissionTask(t, h)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", plan.Generation+":lost", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	initial := awaitReplay(t, h, run.ID)
	if len(initial.Remote) != 1 || initial.Remote[0].OperationID == "" {
		t.Fatalf("missing original task: %+v", initial.Remote)
	}
	before := calls.total.Load()
	path := "runs/" + run.ID
	body := map[string]string{"rule_version": evaluation.HTTPTaskRule}
	var early, retry, late persistence.EvaluationView
	replayCall(t, h, path+"/reevaluate", "early", body, 202, &early)
	fact := appendLateObservation(t, db, run.ID)
	if fact.Call.Handle != fact.Call.OperationID || fact.Call.Handle != initial.Remote[0].OperationID {
		t.Fatal("expected an original task addressed by operation ID")
	}
	waitEvaluation(t, db, early.ID, "completed")
	replayCall(t, h, path+"/reevaluate", "early", body, 200, &retry)
	replayCall(t, h, path+"/reevaluate", "late", body, 202, &late)
	if retry.ID != early.ID || early.ID == late.ID {
		t.Fatal("wrong evaluation identity")
	}
	waitEvaluation(t, db, late.ID, "completed")
	for _, job := range []persistence.EvaluationView{early, late} {
		var status string
		proxyOK(t, db.QueryRowContext(t.Context(), `SELECT COALESCE(body#>>'{remote_tasks,0,facts,records,status}','')
			FROM reports WHERE run_id=$1 AND evaluation_id=$2`, run.ID, job.ID).Scan(&status))
		if (status == "invalid_format") != (job.ID == late.ID) {
			t.Errorf("after late receipt=%t, records status %q", job.ID == late.ID, status)
		}
	}
	if calls.starts.Load() != 1 || calls.total.Load() != before {
		t.Fatal("reassessment must not call the task again")
	}
}

func appendLateObservation(t *testing.T, db *sql.DB, run string) contract.ReceiptFact {
	t.Helper()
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
	return fact
}

// Verify a late observation through normal receipt ingestion and the public
// reassessment route. Only the isolated test database is altered here.
func verifyLateRecords(t *testing.T, h http.Handler, db *sql.DB, path string) {
	t.Helper()
	run := strings.TrimPrefix(path, "runs/")
	ctx := t.Context()
	fact := appendLateObservation(t, db, run)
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
	verifyPublished := func(key, id string, want bool) {
		t.Helper()
		waitEvaluation(t, db, id, "completed")
		var published persistence.EvaluationView
		replayCall(t, h, path+"/reevaluate", key, map[string]string{"rule_version": evaluation.HarnessRule}, 200, &published)
		if published.ID != id || published.Version == "" {
			t.Fatal("archived evaluation lost its version")
		}
		var view persistence.ReportView
		replayCall(t, h, path+"/report?version="+published.Version, "", nil, 200, &view)
		var result evaluation.Result
		proxyOK(t, json.Unmarshal(view.Body, &result))
		if view.EvaluationID != id || len(result.Remote) != 1 || result.Remote[0].AttemptID != fact.Call.AttemptID {
			t.Fatal("archived task lost original attempt")
		}
		facts := result.Remote[0].Facts
		if included := facts != nil && facts.Records != nil && facts.Records.Status == "invalid_format"; included != want {
			t.Fatalf("%s: published inclusion %t, want %t", key, included, want)
		}
	}
	setOperation("wrong-op")
	first := check("late-mismatch", false)
	// The mismatched receipt invalidates the release proof. The worker
	// must hold the accepted evaluation until the test restores the event.
	pending, err := (persistence.Evaluations{DB: db}).PendingEvaluations(ctx, 10)
	proxyOK(t, err)
	recovery, err := (persistence.Runs{DB: db}).RecoverySnapshot(ctx)
	proxyOK(t, err)
	if len(pending) != 0 || len(recovery) != 1 || recovery[0].RunID != run || !recovery[0].TerminalIncomplete ||
		len(recovery[0].Attempts) != 1 || !recovery[0].Attempts[0].IdentityConflict {
		t.Fatalf("identity conflict did not suspend publication: %v, %d recovery runs", pending, len(recovery))
	}
	setOperation(fact.Call.OperationID)
	if check("late-mismatch", false) != first {
		t.Fatal("replayed request lost its original evaluation")
	}
	verifyPublished("late-mismatch", first, false)
	verifyPublished("late-correct", check("late-correct", true), true)
	verifyPublished("verify-original-attempt", check("verify-original-attempt", false), false)
}
