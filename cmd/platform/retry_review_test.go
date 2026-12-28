package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

type rejectedSubmitter struct{ err error }

func (s rejectedSubmitter) Submit(context.Context, string, persistence.Submission) (persistence.AcceptedRun, error) {
	return persistence.AcceptedRun{}, s.err
}
func TestIntakeResponses(t *testing.T) {
	for e, status := range map[error]int{errors.Join(persistence.ErrAdmissionCommitUnknown, sql.ErrNoRows): 503, runtime.ErrIntakePaused: 503, runtime.ErrRecoveryPending: 503, runtime.ErrRunSlotBusy: 409} {
		h := http.NewServeMux()
		transport.RegisterRunSubmission(h, rejectedSubmitter{e}, false)
		replayCall(t, h, "runs", "g:key", persistence.Submission{PlanID: "p", PlanDigest: "d"}, status, nil)
	}
}

// missedReviewScan simulates a worker whose last snapshot just missed COMMIT.
// Every subsequent scan uses the actual PostgreSQL event log.
type missedReviewScan struct {
	persistence.Runs
	missed    bool
	committed chan struct{}
}

func (s *missedReviewScan) FinishReview(ctx context.Context, result persistence.ReviewResult) error {
	if err := s.Runs.FinishReview(ctx, result); err != nil {
		return err
	}
	close(s.committed)
	return nil
}

func (s *missedReviewScan) OutstandingReviews(ctx context.Context) ([]persistence.ReviewResult, error) {
	if !s.missed {
		s.missed = true
		return nil, nil
	}
	return s.Runs.OutstandingReviews(ctx)
}

func checkRetryAndReview(t *testing.T, h http.Handler, db *sql.DB, plan planner.PlanRef) {
	t.Helper()
	ctx := t.Context()
	runs := persistence.Runs{DB: db}
	admission := persistence.Admission{RunID: "first", Source: "api", RequestID: "req1", IdempotencyKey: "g:k", PlanGeneration: plan.Generation, AcceptedAt: time.Now().Add(-time.Second), ArtifactRetention: time.Hour, Submission: persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}}
	if _, err := runs.Accept(ctx, admission); err != nil {
		t.Fatal(err)
	}
	checkAdmissionResolution(t, runs, admission)
	body := map[string]string{"retry_of": "first", "source_plan_id": plan.ID}
	replayCall(t, h, "plans", "", body, 409, nil)
	var diagnostic struct{ Code, Field string }
	replayCall(t, h, "plans", "", map[string]string{"retry_of": "missing", "source_plan_id": plan.ID}, 404, &diagnostic)
	if diagnostic.Code != "retry_source_not_found" {
		t.Fatal(diagnostic)
	}
	replayCall(t, h, "plans", "", map[string]string{"retry_of": "first", "source_plan_id": "different"}, 422, &diagnostic)
	if diagnostic.Code != "retry_execution_mismatch" || diagnostic.Field != "source_plan_id" {
		t.Fatal(diagnostic)
	}
	replayCall(t, h, "plans", "", map[string]any{"retry_of": "first", "source_plan_id": plan.ID, "target_overrides": nil}, 400, nil)
	replayCall(t, h, "plans", "", map[string]string{"retry_of": "first", "source_plan_id": plan.ID, "scenario_id": "other"}, 400, nil)
	startSeq, stopSeq := recordReviewEvidence(t, runs, plan.ID)
	mux := http.NewServeMux()
	worker := &runtime.TrafficRuntime{Reviews: &runtime.ReviewWorker{Store: runs}}
	transport.RegisterReconciliation(mux, runs, worker, false)
	b := persistence.ReviewRequest{Operation: "op", Seq: stopSeq}
	checkReviewIdentity(t, mux, runs, b, startSeq)
	checkReviewFact(t, mux, runs, b)
	var v persistence.ReviewResult
	replayCall(t, mux, "runs/first/reconcile", "k", b, 202, &v)
	if v.ID == "" || v.State != "pending" {
		t.Fatal(v)
	}
	t.Run("missing_review_event", func(t *testing.T) {
		if _, err := db.ExecContext(ctx, `UPDATE run_events SET payload=payload-'reconcile_id' WHERE run_id='first' AND kind='review_accepted'`); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{reconcile_id}',to_jsonb($1::text)) WHERE run_id='first' AND kind='review_accepted'`, v.ID); err != nil {
				t.Error(err)
			}
		}()
		replayCall(t, mux, "runs/first/reconcile", "k", b, 503, nil)
		replayCall(t, mux, "runs/first/reconciliations/"+v.ID, "", nil, 503, nil)
	})
	b.Note = "change"
	replayCall(t, mux, "runs/first/reconcile", "k", b, 409, nil)
	var repeat persistence.ReviewResult
	replayCall(t, mux, "runs/first/reconcile", "new", b, 202, &repeat)
	if repeat.ID != v.ID || repeat.Deadline != v.Deadline {
		t.Fatal(repeat, v)
	}
	var found persistence.ReviewResult
	replayCall(t, mux, "runs/first/reconciliations/"+v.ID, "", nil, 200, &found)
	if found != v {
		t.Fatalf("lookup changed original receipt: got %+v, want %+v", found, v)
	}
	replayCall(t, mux, "runs/other/reconciliations/"+v.ID, "", nil, 404, nil)
	b.Operation = "wrong"
	replayCall(t, mux, "runs/first/reconcile", "k", b, 422, nil)
	pending, err := runs.OutstandingReviews(ctx)
	if err != nil || len(pending) != 1 || pending[0].Deadline != v.Deadline {
		t.Fatal(err, pending)
	}
	for _, wrong := range []persistence.ReviewResult{
		{Run: v.Run, ID: v.ID, Operation: "other", Deadline: v.Deadline, State: "confirmed"},
		{Run: v.Run, ID: v.ID, Operation: v.Operation, Deadline: v.Deadline.Add(time.Minute), State: "confirmed"},
	} {
		if err := runs.FinishReview(ctx, wrong); err == nil {
			t.Fatal("accepted mismatched review completion")
		}
	}
	// A restarted worker resumes the same budget, verifies the persisted receipt
	// and releases the failed original without issuing a second start.
	parent, cancel := context.WithCancel(ctx)
	defer cancel()
	worker.Parent = parent
	scan := &missedReviewScan{Runs: runs, committed: make(chan struct{})}
	worker.Reviews.Store = scan
	worker.Gate = &runtime.AdmissionGate{}
	var releases []executor.ProcessRef
	worker.Reviews.Recovery = runtime.TrafficRecovery{Plans: persistence.Plans{DB: db}, Store: runs, ReleaseOriginal: func(a contract.RecoveryAttempt) error {
		releases = append(releases, executor.ProcessRef{RunID: a.RunID, AttemptID: a.AttemptID, OperationID: a.OperationID, Handle: a.Handle})
		return nil
	}}
	done := make(chan struct{})
	go func() { defer close(done); worker.WatchReviews() }()
	// Recovery uses the original deadline. The worker then has a separate
	// five-second read/commit window. Don't cancel it on a stale pending read.
	select {
	case <-scan.committed:
	case <-time.After(time.Until(v.Deadline.Add(5 * time.Second))):
	case <-ctx.Done():
	}
	cancel()
	<-done
	repeat, err = runs.Review(ctx, "first", v.ID)
	want := executor.ProcessRef{RunID: "first", AttemptID: "a", OperationID: "op", Handle: "pg-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	if len(releases) != 1 || releases[0] != want {
		t.Fatalf("unexpected releases: %v", releases)
	}
	if err != nil || repeat.State != "confirmed" || !repeat.Deadline.Equal(v.Deadline) {
		t.Fatal(repeat, err)
	}
	replayCall(t, mux, "runs/first/reconcile", "k", persistence.ReviewRequest{Operation: "op", Seq: stopSeq}, 202, &repeat)
	if repeat.ID != v.ID || repeat.State != "confirmed" {
		t.Fatal(repeat)
	}
	if err := runs.FinishReview(ctx, repeat); err != nil {
		t.Fatal(err)
	}
	conflicting := repeat
	conflicting.State = "needs_review"
	if err := runs.FinishReview(ctx, conflicting); err == nil {
		t.Fatal("accepted changed outcome")
	}
	checkClosedReview(t, mux, runs, v.ID, startSeq, stopSeq)
	// A valid terminal row alone cannot authorize a retry when the original
	// attempt no longer has a matching step completion.
	_, err = db.ExecContext(ctx, `UPDATE run_events SET kind='lost_step_finish' WHERE run_id='first' AND kind='step_finished' AND attempt_id='a'`)
	if err != nil {
		t.Fatal(err)
	}
	replayCall(t, h, "plans", "", body, 409, nil)
	_, err = db.ExecContext(ctx, `UPDATE run_events SET kind='step_finished' WHERE run_id='first' AND kind='lost_step_finish'`)
	if err != nil {
		t.Fatal(err)
	}
	var refreshed struct {
		planner.PlanRef
		Steps []struct {
			Provider contract.Ref
			Basis    planner.SelectionBasis
		}
	}
	replayCall(t, h, "plans", "", body, 201, &refreshed)
	if len(refreshed.Steps) != 1 || refreshed.Steps[0].Basis != planner.DefaultProvider || refreshed.Steps[0].Provider != (contract.Ref{ID: "mitmdump-replay", Version: "v1"}) {
		t.Fatalf("retry lost original selection: %+v", refreshed.Steps)
	}
	if refreshed.ID == plan.ID || refreshed.Digest != plan.Digest {
		t.Fatal(refreshed)
	}
	admission.RunID = "second"
	admission.RequestID = "req2"
	admission.IdempotencyKey = "g:k2"
	admission.Submission = persistence.Submission{PlanID: refreshed.ID, PlanDigest: refreshed.Digest, RetryOf: "first"}
	if _, err := runs.Accept(ctx, admission); err != nil {
		t.Fatal(err)
	}
	admission.Submission.RetryOf = ""
	if _, err := runs.Accept(ctx, admission); !errors.Is(err, persistence.ErrSubmissionConflict) {
		t.Fatal(err)
	}
}

// A new fact must not acknowledge release using timestamps alone. An old
// request still resolves to its original result during the same interruption.
func checkClosedReview(t *testing.T, mux http.Handler, runs persistence.Runs, original string, startSeq, stopSeq int64) {
	t.Helper()
	ctx := t.Context()
	if _, err := runs.DB.ExecContext(ctx, `UPDATE runs SET cleanup='{}' WHERE run_id='first'`); err != nil {
		t.Fatal(err)
	}
	const path = "runs/first/reconcile"
	var prior persistence.ReviewResult
	replayCall(t, mux, path, "k", persistence.ReviewRequest{Operation: "op", Seq: stopSeq}, 202, &prior)
	if prior.ID != original || prior.State != "confirmed" {
		t.Fatal(prior)
	}
	b := persistence.ReviewRequest{Operation: "op", Seq: startSeq}
	var problem struct{ Code string }
	replayCall(t, mux, path, "fresh", b, 503, &problem)
	if problem.Code != "original_release_unconfirmed" {
		t.Fatal(problem.Code)
	}
	if _, err := runs.DB.ExecContext(ctx, `UPDATE runs SET cleanup='{"reclaimed":true}' WHERE run_id='first'`); err != nil {
		t.Fatal(err)
	}
	b.Note = "verified again"
	var closed persistence.ReviewResult
	replayCall(t, mux, path, "fresh", b, 200, &closed)
	if closed.State != "already_closed" || closed.ID == "" || closed.ID == original {
		t.Fatal(closed)
	}
	if items, err := runs.OutstandingReviews(ctx); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
}

func checkAdmissionResolution(t *testing.T, runs persistence.Runs, a persistence.Admission) {
	t.Helper()
	ctx := t.Context()
	tx, err := runs.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var xid string
	if err := tx.QueryRowContext(ctx, "SELECT pg_current_xact_id()::text").Scan(&xid); err != nil {
		t.Fatal(err)
	}
	candidate := a
	candidate.IdempotencyKey = "g:uncommitted"
	if _, err := runs.ResolveAdmission(ctx, candidate, xid); !errors.Is(err, persistence.ErrAdmissionCommitUnknown) {
		t.Fatalf("in progress: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := runs.ResolveAdmission(ctx, candidate, xid); !errors.Is(err, persistence.ErrAdmissionRolledBack) {
		t.Fatalf("aborted: %v", err)
	}
	// This fixture creates a fresh cluster, before the first XID wraparound.
	if err := runs.DB.QueryRowContext(ctx, "SELECT xmin::text FROM requests WHERE request_id=$1", a.RequestID).Scan(&xid); err != nil {
		t.Fatal(err)
	}
	found, err := runs.ResolveAdmission(ctx, a, xid)
	if err != nil || found.RunID != a.RunID || found.RequestID != a.RequestID || found.StopRequested {
		t.Fatalf("committed: %+v %v", found, err)
	}
	a.RequestID = "wrong"
	if _, err := runs.ResolveAdmission(ctx, a, xid); !errors.Is(err, persistence.ErrAdmissionCommitUnknown) {
		t.Fatalf("wrong candidate: %v", err)
	}
}

func recordReviewEvidence(t *testing.T, runs persistence.Runs, planID string) (int64, int64) {
	t.Helper()
	ctx := t.Context()
	snapshot, err := (persistence.Plans{DB: runs.DB}).Find(ctx, planID)
	if err != nil {
		t.Fatal(err)
	}
	binding := snapshot.Execution.Steps[0].Binding
	provider, err := json.Marshal(binding.ProviderImplementation)
	if err != nil {
		t.Fatal(err)
	}
	executorRef, err := json.Marshal(binding.ExecutorImplementation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runs.DB.ExecContext(ctx, `UPDATE runs SET status='needs_review' WHERE run_id='first'`); err != nil {
		t.Fatal(err)
	}
	if _, err := runs.DB.ExecContext(ctx, `INSERT INTO attempts(attempt_id,run_id,step_key,operation_type,attempt_no,operation_id,provider_ref,executor_ref,binding,binding_digest,status,deadline_at)
 VALUES('a','first','play','start',1,'op',$1,$2,'{}',$3,'pending',now()+interval '1 minute')`, string(provider), string(executorRef), binding.ContractDigest); err != nil {
		t.Fatal(err)
	}
	call := contract.ExecutionCall{RunID: "first", StepKey: "play", AttemptID: "a", OperationID: "op", RequestID: "start", Action: contract.ActionStart,
		Provider: binding.ProviderImplementation, Executor: binding.ExecutorImplementation, BindingDigest: binding.ContractDigest, Deadline: time.Now().Add(time.Minute)}
	const handle = "pg-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	save := func(fact contract.ReceiptFact) int64 {
		t.Helper()
		if err := runs.RecordCall(ctx, call); err != nil {
			t.Fatal(err)
		}
		fact.Call = call
		fact.ObservedAt = time.Now()
		fact.Delivery = contract.Dispatched
		if err := runs.RecordReceipt(ctx, fact); err != nil {
			t.Fatal(err)
		}
		var seq int64
		if err := runs.DB.QueryRowContext(ctx, `SELECT seq FROM run_events WHERE run_id='first' AND result_id=$1`, fact.ResultID).Scan(&seq); err != nil {
			t.Fatal(err)
		}
		return seq
	}
	start := save(contract.ReceiptFact{ResultID: "started", StartHandle: handle})
	call.Action, call.Handle, call.RequestID = contract.ActionStop, handle, "stop"
	stop := save(contract.ReceiptFact{ResultID: "stopped", Snapshot: &contract.OperationSnapshot{Exited: true, Reclaimed: true}})
	return start, stop
}

func checkReviewIdentity(t *testing.T, mux http.Handler, runs persistence.Runs, b persistence.ReviewRequest, startSeq int64) {
	t.Helper()
	var callSeq int64
	if err := runs.DB.QueryRowContext(t.Context(), `SELECT seq FROM run_events WHERE run_id='first' AND kind='execution_call_recorded' AND internal_request_id='start'`).Scan(&callSeq); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, field string
		seq         int64
	}{
		{"operation", "{fact,call,operation_id}", b.Seq},
		{"binding", "{fact,call,binding_digest}", b.Seq},
		{"handle", "{fact,call,handle}", b.Seq},
		{"request", "{fact,call,request_id}", b.Seq},
		{"start_operation", "{call,operation_id}", callSeq},
		{"start_handle", "{fact,start_handle}", startSeq},
		{"result", "{fact,result_id}", b.Seq},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			var saved string
			if err := runs.DB.QueryRowContext(ctx, `SELECT payload::text FROM run_events WHERE run_id='first' AND seq=$1`, tc.seq).Scan(&saved); err != nil {
				t.Fatal(err)
			}
			if _, err := runs.DB.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,$2::text[],'"wrong"') WHERE run_id='first' AND seq=$1`, tc.seq, tc.field); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := runs.DB.ExecContext(ctx, `UPDATE run_events SET payload=$2::jsonb WHERE run_id='first' AND seq=$1`, tc.seq, saved); err != nil {
					t.Error(err)
				}
			}()
			snapshot, err := runs.RecoverySnapshot(ctx)
			if err != nil || len(snapshot) != 1 || len(snapshot[0].Attempts) != 1 || !snapshot[0].Attempts[0].IdentityConflict {
				t.Fatalf("recovery missed identity conflict: %v", err)
			}
			replayCall(t, mux, "runs/first/reconcile", "bad-"+tc.name, b, 422, nil)
			err = runs.CompleteTrafficStep(ctx, persistence.TrafficCompletion{
				RunID: "first", StepKey: "play", AttemptID: "a", FailureCode: "recovery_result_unconfirmed", FinishedAt: time.Now(),
			})
			if !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("expected no verified attempt for conflicting evidence, got %v", err)
			}
		})
	}
}

func checkReviewFact(t *testing.T, mux http.Handler, runs persistence.Runs, b persistence.ReviewRequest) {
	ctx := t.Context()
	var saved string
	var observed time.Time
	if err := runs.DB.QueryRowContext(ctx, `SELECT payload::text,observed_at FROM run_events WHERE run_id='first' AND seq=$1`, b.Seq).Scan(&saved, &observed); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]string{
		"digest":    `payload=jsonb_set(payload,'{digest}',to_jsonb(repeat('a',64)))`,
		"body":      `payload=jsonb_set(payload,'{fact,error_code}','"changed"')`,
		"timestamp": `observed_at=observed_at-interval '100 milliseconds'`,
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if _, err := runs.DB.ExecContext(ctx, `UPDATE run_events SET payload=$2::jsonb,observed_at=$3 WHERE run_id='first' AND seq=$1`, b.Seq, saved, observed); err != nil {
					t.Error(err)
				}
			}()
			if _, err := runs.DB.ExecContext(ctx, "UPDATE run_events SET "+change+" WHERE run_id='first' AND seq=$1", b.Seq); err != nil {
				t.Fatal(err)
			}
			replayCall(t, mux, "runs/first/reconcile", "bad-"+name, b, 422, nil)
		})
	}
}
