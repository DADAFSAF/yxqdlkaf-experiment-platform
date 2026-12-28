package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
)

type lostPublication struct{ persistence.Evaluations }

func (p lostPublication) Publish(ctx context.Context, j evaluation.Job, r evaluation.Result) error {
	if err := p.Evaluations.Publish(ctx, j, r); err != nil {
		return err
	}
	return persistence.ErrExecutionWriteUnknown
}

type unexpectedRead struct{ t *testing.T }

func (s unexpectedRead) Open(context.Context, contract.Ref) (io.ReadCloser, error) {
	s.t.Fatal("remote summary should not read a file")
	return nil, nil
}

func TestEvaluationRestartWithoutExecution(t *testing.T) {
	ctx := t.Context()
	calls := new(admissionCalls)
	settings := admissionTaskSettings(t, calls)
	h, db := replayService(t, settings)
	plan := freezeAdmissionTask(t, h)
	var frozen string
	proxyOK(t, db.QueryRowContext(ctx, `SELECT snapshot->>'evaluation_rule' FROM plans WHERE plan_id=$1`, plan.ID).Scan(&frozen))
	if frozen != evaluation.HTTPTaskRule {
		t.Fatal("preview did not freeze task rule", frozen)
	}
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", plan.Generation+":eval", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	result := awaitReplay(t, h, run.ID)
	if len(result.Remote) != 1 || result.Remote[0].OperationID == "" {
		t.Fatal("missing remote identity")
	}
	initialCalls := calls.total.Load()
	if initialCalls < 2 || calls.starts.Load() != 1 {
		t.Fatal("expected one task")
	}
	path := "runs/" + run.ID
	var initial persistence.ReportView
	replayCall(t, h, path+"/report", "", nil, 200, &initial)
	h.(*serviceWithShutdown).Shutdown()
	store := persistence.Evaluations{DB: db}
	request := evaluation.Reassessment{Rule: evaluation.HTTPTaskRule}
	// Lose the first publication response after a real atomic commit.
	accepted, err := store.Reassess(ctx, run.ID, "lost-publication", request)
	proxyOK(t, err)
	worker := evaluation.Worker{Repository: lostPublication{store}, Artifacts: unexpectedRead{t}}
	if err := worker.Sweep(ctx); !errors.Is(err, persistence.ErrExecutionWriteUnknown) {
		t.Fatalf("publish: %v", err)
	}
	proxyOK(t, worker.Sweep(ctx))
	// Another job has been claimed when the process exits.
	interrupted, err := store.Reassess(ctx, run.ID, "interrupted", request)
	proxyOK(t, err)
	original, ok, err := store.Begin(ctx, interrupted.ID, evaluation.MaxAttempts)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	// A crashed process may also have consumed the final allowed claim.
	exhausted, err := store.Reassess(ctx, run.ID, "exhausted", request)
	proxyOK(t, err)
	for range evaluation.MaxAttempts {
		if _, ok, err := store.Begin(ctx, exhausted.ID, evaluation.MaxAttempts); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	// The same shutdown also lost notification of a separate terminal Run.
	_, err = db.ExecContext(ctx, `INSERT INTO runs(run_id,plan_id,status,accepted_at,run_deadline_at,artifact_retention_ms,finished_at,slot_released_at,cleanup)
 VALUES('silent',$1,'completed',now(),now()+interval '1 minute',1000,now(),now(),'{"reclaimed":true}')`, plan.ID)
	proxyOK(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,kind,occurred_at,observed_at,payload)
 SELECT run_id,1,'run_finished',finished_at,finished_at,'{"status":"completed","evaluation_id":"silent-initial"}' FROM runs WHERE run_id='silent';
 UPDATE runs SET outcome_event_seq=1 WHERE run_id='silent';
 INSERT INTO evaluations(evaluation_id,run_id,rule_version,state,initial,fixed_inputs,created_at)
 VALUES('silent-initial','silent','http-task-v1','pending',true,'{"run_status":"completed"}',now())`)
	proxyOK(t, err)
	readOnly := settings
	readOnly.ReadOnly = true
	ro, rodb, err := configureService(ctx, readOnly, false)
	proxyOK(t, err)
	defer rodb.Close()
	replayCall(t, ro, path+"/report", "", nil, 200, nil)
	replayCall(t, ro, path+"/reevaluate", "isolated", request, 503, nil)
	checkAttempts(t, db, "silent-initial", 0, "pending")
	checkAttempts(t, db, interrupted.ID, 1, "running")
	checkAttempts(t, db, exhausted.ID, evaluation.MaxAttempts, "running")
	restart, reopened, err := configureService(ctx, settings, false)
	proxyOK(t, err)
	defer reopened.Close()
	shutdown := sync.OnceFunc(restart.(*serviceWithShutdown).Shutdown)
	defer shutdown()
	waitEvaluation(t, reopened, "silent-initial", "completed")
	checkAttempts(t, reopened, "silent-initial", 1, "completed")
	waitEvaluation(t, reopened, interrupted.ID, "completed")
	checkAttempts(t, reopened, accepted.ID, 1, "completed")
	checkAttempts(t, reopened, interrupted.ID, 2, "completed")
	waitEvaluation(t, reopened, exhausted.ID, "failed")
	checkAttempts(t, reopened, exhausted.ID, evaluation.MaxAttempts, "failed")
	var failed persistence.EvaluationView
	replayCall(t, restart, path+"/reevaluate", "exhausted", request, 200, &failed)
	if failed.ID != exhausted.ID || failed.State != "failed" {
		t.Fatal(failed)
	}
	for key, want := range map[string]string{"lost-publication": accepted.ID, "interrupted": interrupted.ID} {
		var check persistence.EvaluationView
		replayCall(t, restart, path+"/reevaluate", key, request, 200, &check)
		if check.ID != want || check.State != "completed" {
			t.Fatal("changed reassessment", check)
		}
		replayCall(t, restart, path+"/reevaluate", key, map[string]string{"rule_version": "other"}, 409, nil)
	}
	var same bool
	proxyOK(t, reopened.QueryRowContext(ctx, `SELECT fixed_inputs=$2::jsonb FROM evaluations WHERE evaluation_id=$1`, interrupted.ID, string(original.FixedInputs)).Scan(&same))
	if !same {
		t.Fatal("recovery changed the original evidence cutoff")
	}
	var latest persistence.ReportView
	replayCall(t, restart, path+"/report?version=v3", "", nil, 200, &latest)
	if latest.EvaluationID != interrupted.ID {
		t.Fatal("version changed", latest.EvaluationID)
	}
	var first persistence.ReportView
	replayCall(t, restart, path+"/report", "", nil, 200, &first)
	if first.Version != "v1" || first.EvaluationID != initial.EvaluationID || string(first.Body) != string(initial.Body) {
		t.Fatal("initial report changed")
	}
	draft := retrospective.Draft{Source: "human", Notes: retrospective.Notes{Title: "回归", Facts: "已核对\nBearer example-private"}, Reports: []retrospective.Reference{{RunID: run.ID, ReportID: first.ID, Version: first.Version}}}
	var rev retrospective.Revision
	replayCall(t, restart, "retrospectives", "", draft, 201, &rev)
	// Two clients revise the same base, while the old version remains exportable.
	draft.ID, draft.Base = rev.ID, rev.Version
	draft.Reports[0].Version = latest.Version
	ready := make(chan struct{})
	codes := make(chan int, 2)
	for _, source := range []string{"human", "agent"} {
		draft.Source = source
		body, err := json.Marshal(draft)
		proxyOK(t, err)
		go func() {
			req := httptest.NewRequest("POST", "/api/v3/retrospectives", strings.NewReader(string(body)))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			<-ready
			restart.ServeHTTP(w, req)
			codes <- w.Code
		}()
	}
	close(ready)
	a, b := <-codes, <-codes
	if (a != 201 || b != 409) && (a != 409 || b != 201) {
		t.Fatalf("concurrent revisions: %d %d", a, b)
	}
	for range 2 {
		w := httptest.NewRecorder()
		restart.ServeHTTP(w, httptest.NewRequest("GET", "/api/v3/retrospectives/"+rev.ID+"/export?version="+rev.Version, nil))
		text := w.Body.String()
		if w.Code != 200 || !strings.Contains(text, first.EvaluationID) || strings.Contains(text, latest.EvaluationID) || strings.Contains(text, "example-private") || !strings.Contains(text, result.Remote[0].OperationID) {
			t.Fatalf("incorrect export %d %s", w.Code, text)
		}
	}
	var versions int
	proxyOK(t, db.QueryRowContext(ctx, "SELECT count(*) FROM reports WHERE run_id=$1", run.ID).Scan(&versions))
	if versions != 3 || calls.total.Load() != initialCalls {
		t.Fatalf("versions=%d calls=%d want=%d", versions, calls.total.Load(), initialCalls)
	}
	shutdown()
	t.Run("publication_order", func(t *testing.T) {
		// Both reassessments exist before either response. Block the first
		// publisher so another sweep can finish the second one first.
		a, err := store.Reassess(ctx, run.ID, "first-key", request)
		proxyOK(t, err)
		b, err := store.Reassess(ctx, run.ID, "second-key", request)
		proxyOK(t, err)
		paused := delayedPublication{store, a.ID, make(chan struct{}), make(chan struct{})}
		w := evaluation.Worker{Repository: paused, Artifacts: unexpectedRead{t}}
		bounded, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- w.Sweep(bounded) }()
		select {
		case <-paused.waiting:
		case err := <-done:
			t.Fatalf("first publication not paused: %v", err)
		case <-bounded.Done():
			t.Fatal(bounded.Err())
		}
		second := w.Sweep(bounded)
		close(paused.resume)
		proxyOK(t, <-done)
		proxyOK(t, second)
		for job, want := range map[string]string{a.ID: "v5", b.ID: "v4"} {
			var version string
			proxyOK(t, db.QueryRowContext(ctx, "SELECT version FROM reports WHERE evaluation_id=$1", job).Scan(&version))
			if version != want {
				t.Fatalf("got %s want %s", version, want)
			}
			checkAttempts(t, db, job, 1, "completed")
		}
		if calls.total.Load() != initialCalls {
			t.Fatal("reassessment called task service")
		}
	})
}

type delayedPublication struct {
	persistence.Evaluations
	id              string
	waiting, resume chan struct{}
}

func (p delayedPublication) Publish(ctx context.Context, j evaluation.Job, r evaluation.Result) error {
	if j.ID == p.id {
		close(p.waiting)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.resume:
		}
	}
	return p.Evaluations.Publish(ctx, j, r)
}

func checkAttempts(t *testing.T, db *sql.DB, id string, n int, state string) {
	t.Helper()
	var count int
	var got string
	proxyOK(t, db.QueryRowContext(t.Context(), "SELECT recovery_attempts,state FROM evaluations WHERE evaluation_id=$1", id).Scan(&count, &got))
	if count != n || state != got {
		t.Fatalf("attempts=%d state=%s want %d %s", count, got, n, state)
	}
}
func waitEvaluation(t *testing.T, db *sql.DB, id, state string) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		var got string
		proxyOK(t, db.QueryRowContext(t.Context(), "SELECT state FROM evaluations WHERE evaluation_id=$1", id).Scan(&got))
		if got == state {
			return
		}
	}
	t.Fatalf("evaluation %s never reached %s", id, state)
}
