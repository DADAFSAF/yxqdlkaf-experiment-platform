package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

func checkTerminalConflict(t *testing.T, db *sql.DB, run, status string) {
	t.Helper()
	var conflicts, other int
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT
 count(*) FILTER(WHERE kind='execution_receipt_conflict'),
 count(*) FILTER(WHERE kind='execution_receipt_recorded' AND payload#>>'{fact,snapshot,RemoteStatus}'<>$2)
 FROM run_events WHERE run_id=$1`, run, status).Scan(&conflicts, &other))
	if conflicts != 1 || other != 0 {
		t.Fatalf("conflict count %d, inconsistent observations %d", conflicts, other)
	}
}

// Simulate a pre-fix ledger with two different terminal observations.
func checkHistoricalTaskConflict(t *testing.T, h http.Handler, db *sql.DB, run string) {
	t.Helper()
	ctx := t.Context()
	var seq int64
	proxyOK(t, db.QueryRowContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{fact,snapshot,RemoteStatus}','"succeeded"')
 WHERE run_id=$1 AND kind='execution_receipt_recorded' AND payload#>>'{fact,snapshot,CleanupPending}'='true'
 RETURNING seq`, run).Scan(&seq))
	checkDisputedTask(t, h, db, run)
	if _, err := db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{fact,snapshot,RemoteStatus}','"failed"') WHERE run_id=$1 AND seq=$2`, run, seq); err != nil {
		t.Fatal(err)
	}
	var view struct {
		Released *time.Time `json:"slot_released_at"`
	}
	replayCall(t, h, "runs/"+run, "", nil, 200, &view)
	if view.Released == nil {
		t.Fatal("restored evidence not recognized")
	}
}

func checkDisputedTask(t *testing.T, h http.Handler, db *sql.DB, run string) {
	t.Helper()
	ctx := t.Context()
	runs := persistence.Runs{DB: db}
	attempts, err := runs.RecoveryAttempts(ctx, run)
	proxyOK(t, err)
	if len(attempts) != 1 || !attempts[0].IdentityConflict || attempts[0].Reclaimed || attempts[0].ReleaseObservedAt != nil {
		t.Fatal("contradictory history accepted on startup")
	}
	isolated, err := new(runtime.AdmissionGate).Refresh(ctx, runs)
	proxyOK(t, err)
	if len(isolated) != 1 || !isolated[0].TerminalIncomplete {
		t.Fatal("missing quarantine after restart")
	}
	var view struct {
		Released *time.Time `json:"slot_released_at"`
	}
	replayCall(t, h, "runs/"+run, "", nil, 200, &view)
	if view.Released != nil {
		t.Fatal("disputed release shown in progress")
	}
}

func TestHTTPTaskContradictoryStart(t *testing.T) {
	calls := new(admissionCalls)
	h, db := replayService(t, admissionTaskSettings(t, calls))
	plan := freezeAdmissionTask(t, h)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", plan.Generation+":conflict", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	awaitReplay(t, h, run.ID)
	ctx := t.Context()
	store := persistence.Runs{DB: db}
	var raw []byte
	var review persistence.ReviewRequest
	proxyOK(t, db.QueryRowContext(ctx, `SELECT seq,payload#>'{fact,call}' FROM run_events
 WHERE run_id=$1 AND kind='execution_receipt_recorded' AND payload#>>'{fact,call,action}'='start'`, run.ID).Scan(&review.Seq, &raw))
	var start contract.ExecutionCall
	proxyOK(t, json.Unmarshal(raw, &start))
	review.Operation = start.OperationID
	proxyOK(t, store.RecordReceipt(ctx, contract.ReceiptFact{Call: start, ResultID: "late", Delivery: contract.NotDispatched, ObservedAt: time.Now()}))
	if _, err := store.AcceptReview(ctx, run.ID, "test:conflict", review); !errors.Is(err, persistence.ErrReviewEvidence) {
		t.Errorf("accepted disputed proof: %v", err)
	}
	checkDisputedTask(t, h, db, run.ID)
	appendLateObservation(t, db, run.ID)
	var job persistence.EvaluationView
	replayCall(t, h, "runs/"+run.ID+"/reevaluate", "test:disputed", map[string]string{"rule_version": evaluation.HTTPTaskRule}, 202, &job)
	var state, records string
	proxyOK(t, db.QueryRowContext(ctx, `SELECT state, COALESCE(fixed_inputs#>>'{remote_tasks,0,facts,records,status}','')
 FROM evaluations WHERE evaluation_id=$1 AND run_id=$2`, job.ID, run.ID).Scan(&state, &records))
	if state != "pending" || records == "invalid_format" {
		t.Errorf("reassessment trusted disputed observation: state=%q records=%q", state, records)
	}
}

func TestHTTPTaskConflictingControl(t *testing.T) {
	t.Run("returned-handle", func(t *testing.T) { checkConflictingControl(t, true) })
	t.Run("lost-response", func(t *testing.T) { checkConflictingControl(t, false) })
}

func checkConflictingControl(t *testing.T, returned bool) {
	t.Helper()
	calls := new(admissionCalls)
	settings := admissionTaskSettings(t, calls)
	h, db := replayService(t, settings)
	plan := freezeAdmissionTask(t, h)
	h.(*serviceWithShutdown).Shutdown()
	ctx := t.Context()
	store := persistence.Runs{DB: db}
	service, _, stop, err := assembleRecording(ctx, store, new(runtime.AdmissionGate), settings, &startupRecovery{})
	proxyOK(t, err)
	defer stop()
	router := service.(*runtime.TrafficRuntime).Dispatch.Router
	op, _ := seedInterruptedTask(t, db, plan, "restart")
	start := (contract.StartCall{RequestID: "first", Intent: op}).ExecutionCall()
	if returned {
		proxyOK(t, store.RecordReceipt(ctx, contract.ReceiptFact{Call: start, ResultID: "started", Delivery: contract.Dispatched, StartHandle: op.OperationID, ObservedAt: time.Now()}))
	}
	check := contract.ControlCall{RunID: op.RunID, StepKey: op.StepKey, AttemptID: op.AttemptID, OperationID: op.OperationID,
		Provider: op.Provider, Executor: op.Executor, Binding: op.Binding, BindingDigest: op.BindingDigest,
		Action: contract.ActionInspect, RequestID: "in-flight", Handle: op.OperationID, Deadline: op.Deadline}
	sample := check
	sample.RequestID = "observed"
	proxyOK(t, store.RecordCall(ctx, sample.ExecutionCall()))
	proxyOK(t, store.ValidateControlDispatch(ctx, sample))
	running := contract.ReceiptFact{Call: sample.ExecutionCall(), ResultID: "running", Delivery: contract.Dispatched, ObservedAt: time.Now().UTC().Truncate(time.Microsecond), Snapshot: &contract.OperationSnapshot{RemoteStatus: "running"}}
	proxyOK(t, store.RecordReceipt(ctx, running))
	proxyOK(t, store.MarkTrafficStepStarted(ctx, op))
	cancel := check
	cancel.Action, cancel.RequestID = contract.ActionStop, "cancel"
	controls := []contract.ControlCall{check, cancel}
	for _, c := range controls {
		proxyOK(t, store.RecordCall(ctx, c.ExecutionCall()))
		proxyOK(t, store.ValidateControlDispatch(ctx, c))
	}
	proxyOK(t, store.RecordReceipt(ctx, contract.ReceiptFact{Call: start, ResultID: "late", Delivery: contract.NotDispatched, ObservedAt: time.Now()}))
	attempts, err := store.RecoveryAttempts(ctx, op.RunID)
	proxyOK(t, err)
	if len(attempts) != 1 || !attempts[0].IdentityConflict {
		t.Error("disputed observation classified as a clean non-delivery")
	}
	if err := store.MarkTrafficStepStarted(ctx, op); err == nil {
		t.Error("projected a disputed start")
	}
	if err := store.RecordStepReady(ctx, running); !errors.Is(err, persistence.ErrReceiptConflict) {
		t.Errorf("published disputed readiness: %v", err)
	}
	for _, c := range controls {
		reply, err := router.Control(ctx, c)
		if !errors.Is(err, persistence.ErrReceiptConflict) || reply.Delivery != contract.NotDispatched || calls.total.Load() != 0 {
			t.Errorf("forwarded disputed %s: delivery=%s err=%v requests=%d", c.Action, reply.Delivery, err, calls.total.Load())
		}
	}
}

// Exercise the same durable event through the progress and startup readers.
// Only the isolated copy is damaged. A Run summary is not a release proof.
func TestTaskReleaseNeedsTerminalInspect(t *testing.T) {
	calls := new(admissionCalls)
	h, db := replayService(t, admissionTaskSettings(t, calls))
	plan := freezeAdmissionTask(t, h)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", plan.Generation+":proof", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	awaitReplay(t, h, run.ID)
	ctx := t.Context()
	runs := persistence.Runs{DB: db}
	var seq int64
	var original string
	proxyOK(t, db.QueryRowContext(ctx, `SELECT seq,payload::text FROM run_events
 WHERE run_id=$1 AND kind='execution_receipt_recorded'
 AND payload #>> '{fact,call,action}'='inspect' AND payload#>>'{fact,snapshot,Reclaimed}'='true'`, run.ID).Scan(&seq, &original))

	var review persistence.ReviewRequest
	proxyOK(t, db.QueryRowContext(ctx, `SELECT seq,payload#>>'{fact,call,operation_id}' FROM run_events
 WHERE run_id=$1 AND kind='execution_receipt_recorded' AND payload#>>'{fact,call,action}'='start'`, run.ID).Scan(&review.Seq, &review.Operation))
	reviewPath := "runs/" + run.ID + "/reconcile"
	initialCalls := calls.total.Load()
	check := func(t *testing.T, want bool) {
		t.Helper()
		var view struct {
			Released *time.Time `json:"slot_released_at"`
		}
		replayCall(t, h, "runs/"+run.ID, "", nil, 200, &view)
		attempts, err := runs.RecoveryAttempts(ctx, run.ID)
		proxyOK(t, err)
		gate := new(runtime.AdmissionGate)
		isolated, err := gate.Refresh(ctx, runs)
		proxyOK(t, err)
		if !want {
			if _, err := gate.Acquire("next"); !errors.Is(err, runtime.ErrRecoveryPending) {
				t.Fatalf("recovery gate accepted disputed release: %v", err)
			}
			var problem struct{ Code string }
			replayCall(t, h, reviewPath, "test:disputed", review, 503, &problem)
			if problem.Code != "original_release_unconfirmed" {
				t.Fatal(problem.Code)
			}
		}
		if len(attempts) != 1 {
			t.Fatalf("expected original attempt, got %d", len(attempts))
		}
		if attempts[0].Reclaimed != want || (attempts[0].ReleaseObservedAt != nil) != want ||
			(view.Released != nil) != want || (len(isolated) == 0) != want || !want && (len(isolated) != 1 || !isolated[0].TerminalIncomplete || isolated[0].RunID != run.ID) {
			t.Errorf("want released=%t, progress=%v, reclaimed=%v, observed=%v, isolated=%d", want, view.Released, attempts[0].Reclaimed, attempts[0].ReleaseObservedAt, len(isolated))
		}
	}
	check(t, true)
	t.Run("exit_without_release", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(jsonb_set(payload,
 '{fact,snapshot,Reclaimed}', 'false'), '{fact,snapshot,CleanupPending}', 'true') WHERE run_id=$1 AND seq=$2`, run.ID, seq)
		proxyOK(t, err)
		check(t, false)
		attempts, err := runs.RecoveryAttempts(ctx, run.ID)
		proxyOK(t, err)
		if len(attempts) != 1 || !attempts[0].ExitObserved {
			t.Fatal("pending release concealed confirmed exit")
		}
	})
	for _, tc := range []struct{ name, path, value string }{
		{"release_is_string", "{fact,snapshot,Reclaimed}", `"true"`},
		{"exit_is_string", "{fact,snapshot,Exited}", `"true"`},
		{"no_exit", "{fact,snapshot,Exited}", "false"},
		{"cleanup_pending", "{fact,snapshot,CleanupPending}", "true"},
		{"running", "{fact,snapshot,RemoteStatus}", `"running"`},
		{"unrecognized", "{fact,snapshot,RemoteStatus}", `"other"`},
		{"uncertain", "{fact,delivery}", `"unknown"`},
		{"query_error", "{fact,error_code}", `"deadline_exceeded"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set($1::jsonb,$2::text[],$3::jsonb) WHERE run_id=$4 AND seq=$5`, original, tc.path, tc.value, run.ID, seq)
			proxyOK(t, err)
			check(t, false)
		})
	}
	_, err := db.ExecContext(ctx, `UPDATE run_events SET payload=$1::jsonb WHERE run_id=$2 AND seq=$3`, original, run.ID, seq)
	proxyOK(t, err)
	check(t, true)
	var result persistence.ReviewResult
	replayCall(t, h, reviewPath, "test:disputed", review, 200, &result)
	if result.State != "already_closed" || result.ID == "" {
		t.Fatal(result)
	}
	if calls.starts.Load() != 1 || calls.total.Load() != initialCalls {
		t.Fatal("release inspection repeated the task")
	}
}
