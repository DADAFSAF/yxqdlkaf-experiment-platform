package main

import (
	"context"
	"database/sql/driver"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

// Hide the acknowledgement of a real committed admission from Runtime.
type lostAdmissionReply struct {
	persistence.Runs
	release   chan struct{}
	first     *atomic.Bool
	committed chan persistence.StepWindow
	confirm   chan struct{}
}

func (s lostAdmissionReply) RecordStepWindow(ctx context.Context, run, step string, w persistence.StepWindow) error {
	if err := s.Runs.RecordStepWindow(ctx, run, step, w); err != nil {
		return err
	}
	if s.first.CompareAndSwap(false, true) {
		s.committed <- w
		return persistence.ErrExecutionWriteUnknown
	}
	select {
	case <-s.confirm:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s lostAdmissionReply) Accept(ctx context.Context, a persistence.Admission) (persistence.AcceptedRun, error) {
	if _, err := s.Runs.Accept(ctx, a); err != nil {
		return persistence.AcceptedRun{}, err
	}
	var xid string
	if err := s.DB.QueryRowContext(ctx, "SELECT xmin::text FROM requests WHERE request_id=$1", a.RequestID).Scan(&xid); err != nil {
		return persistence.AcceptedRun{}, err
	}
	return persistence.AcceptedRun{}, &persistence.UnconfirmedAdmission{TransactionID: xid, Cause: driver.ErrBadConn}
}
func (s lostAdmissionReply) ResolveAdmission(ctx context.Context, a persistence.Admission, xid string) (persistence.AcceptedRun, error) {
	select {
	case <-s.release:
		return s.Runs.ResolveAdmission(ctx, a, xid)
	case <-ctx.Done():
		return persistence.AcceptedRun{}, ctx.Err()
	}
}

func TestCommittedAdmissionAfterLostReply(t *testing.T) {
	t.Run("confirmed", func(t *testing.T) { checkLostReply(t, false) })
	t.Run("expired", func(t *testing.T) { checkLostReply(t, true) })
}

func checkLostReply(t *testing.T, expire bool) {
	t.Helper()
	var starts atomic.Int32
	settings := harnessTestSettings(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/tasks":
			starts.Add(1)
			w.WriteHeader(http.StatusAccepted)
		case "GET /v1/tasks/" + remoteTaskID:
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"run_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","status":"succeeded"}`))
	}))
	_, db, err := configureService(t.Context(), settings, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	runs := persistence.Runs{DB: db}
	gate := &runtime.AdmissionGate{}
	if _, err := gate.Refresh(t.Context(), runs); err != nil {
		t.Fatal(err)
	}
	service, _, stop, err := assembleRecording(t.Context(), runs, gate, settings, &startupRecovery{})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	release := make(chan struct{})
	committed := make(chan persistence.StepWindow, 1)
	confirm := make(chan struct{})
	service.(*runtime.TrafficRuntime).Store = lostAdmissionReply{runs, release, new(atomic.Bool), committed, confirm}
	mux := http.NewServeMux()
	if err := transport.RegisterScenarios(mux, persistence.Scenarios{DB: db}, false); err != nil {
		t.Fatal(err)
	}
	if err := installPreview(mux, db, settings); err != nil {
		t.Fatal(err)
	}
	transport.RegisterRunSubmission(mux, service, false)
	plan := freezeHarnessTask(t, mux)
	body := persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}
	replayCall(t, mux, "runs", "test:original", body, 503, nil)
	var result struct {
		ID string `json:"run_id"`
	}
	replayCall(t, mux, "runs", "test:original", body, 202, &result)
	replayCall(t, mux, "runs", "test:other", body, 503, nil)
	if result.ID == "" || starts.Load() != 0 {
		t.Fatal("unexpected early handoff")
	}
	close(release)
	var window persistence.StepWindow
	select {
	case window = <-committed:
	case <-time.After(4 * time.Second):
		t.Fatal("no committed window")
	}
	var attempts int
	if err := db.QueryRow("SELECT count(*) FROM attempts WHERE run_id=$1", result.ID).Scan(&attempts); err != nil || attempts != 0 || starts.Load() != 0 {
		t.Fatalf("premature dispatch: %v attempts=%d", err, attempts)
	}
	if expire {
		time.Sleep(time.Until(window.Deadline) + time.Millisecond)
	}
	close(confirm)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		var released bool
		if err := db.QueryRow("SELECT slot_released_at IS NOT NULL FROM runs WHERE run_id=$1", result.ID).Scan(&released); err != nil {
			t.Fatal(err)
		}
		if released {
			var count int
			if err := db.QueryRow("SELECT count(*) FROM run_events WHERE kind='run_accepted'").Scan(&count); err != nil {
				t.Fatal(err)
			}
			page, err := runs.Timeline(t.Context(), result.ID, 0, 100)
			if err != nil || len(page.Snapshot.Steps) != 1 {
				t.Fatalf("read step timeline: %v", err)
			}
			step := page.Snapshot.Steps[0]
			if step.Schedulable == nil || step.Deadline == nil || !step.Schedulable.Equal(window.Eligible) || !step.Deadline.Equal(window.Deadline) {
				t.Fatal("timeline lost original window")
			}
			if expire {
				if err := db.QueryRow("SELECT count(*) FROM attempts WHERE run_id=$1", result.ID).Scan(&attempts); err != nil {
					t.Fatal(err)
				}
				if attempts != 0 || starts.Load() != 0 || page.Snapshot.Status != "failed" || page.Snapshot.OutcomeReason != "deadline_exceeded" || step.ErrorCode != "deadline_exceeded" {
					t.Fatalf("expired window: %+v, attempts=%d starts=%d", page.Snapshot, attempts, starts.Load())
				}
				checkReleaseProof(t, runs, result.ID, body)
				return
			}
			if page.Snapshot.Status != "completed" {
				t.Fatalf("unexpected status %s", page.Snapshot.Status)
			}
			var matched int
			err = db.QueryRow(`SELECT count(*) FROM step_runs s JOIN attempts a USING(run_id,step_key)
 JOIN run_events e USING(run_id,step_key)
 WHERE s.run_id=$1 AND e.kind='step_schedulable' AND e.occurred_at=s.schedulable_at
 AND s.schedulable_at=$2 AND s.step_deadline_at=$3 AND a.deadline_at=s.step_deadline_at
 AND e.seq < (SELECT min(seq) FROM run_events WHERE run_id=$1 AND kind='start_intent_recorded')`, result.ID, window.Eligible, window.Deadline).Scan(&matched)
			if err != nil || matched != 1 {
				t.Fatalf("window/intent mismatch count=%d error=%v", matched, err)
			}
			if count != 1 || starts.Load() != 1 {
				t.Fatalf("acceptances=%d starts=%d", count, starts.Load())
			}
			checkReleaseProof(t, runs, result.ID, body)
			checkSubmissionProof(t, mux, runs, result.ID, body)
			if starts.Load() != 1 {
				t.Fatalf("duplicate dispatch: %d", starts.Load())
			}
			return
		}
	}
	t.Fatalf("original Run did not complete, starts=%d", starts.Load())
}

func checkSubmissionProof(t *testing.T, h http.Handler, runs persistence.Runs, id string, body persistence.Submission) {
	t.Helper()
	const key = "test:original"
	change := func(t *testing.T, query string, extra ...any) {
		t.Helper()
		res, err := runs.DB.ExecContext(t.Context(), query, append([]any{id}, extra...)...)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("fixture rows: %d %v", n, err)
		}
	}
	for _, tc := range []struct {
		name, alter, restore string
		restoreArgs          []any
	}{
		{"wrong_request", `UPDATE run_events SET payload='{"source_request_id":"other"}' WHERE run_id=$1 AND seq=1`,
			`UPDATE run_events SET payload=jsonb_build_object('source_request_id',(SELECT request_id FROM requests WHERE run_id=$1 AND operation='submit')) WHERE run_id=$1 AND seq=1`, nil},
		{"wrong_acceptance_time", `UPDATE requests SET accepted_at=accepted_at+interval '1 second' WHERE run_id=$1 AND operation='submit'`,
			`UPDATE requests SET accepted_at=(SELECT accepted_at FROM runs WHERE run_id=$1) WHERE run_id=$1 AND operation='submit'`, nil},
		{"wrong_plan_digest", `UPDATE plans SET digest=repeat('0',64) WHERE plan_id=(SELECT plan_id FROM runs WHERE run_id=$1)`,
			`UPDATE plans SET digest=$2 WHERE plan_id=(SELECT plan_id FROM runs WHERE run_id=$1)`, []any{body.PlanDigest}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			change(t, tc.alter)
			defer change(t, tc.restore, tc.restoreArgs...)
			replayCall(t, h, "runs", key, body, 503, nil)
		})
	}
	changed := body
	changed.RetryOf = id
	replayCall(t, h, "runs", key, changed, 409, nil)
	var got struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", key, body, 202, &got)
	if got.ID != id {
		t.Fatalf("original Run changed: %s", got.ID)
	}
}

// Exercise the same committed Run at each interrupted release boundary.
// The fixture owns an isolated database. No tool calls are replayed.
func checkReleaseProof(t *testing.T, runs persistence.Runs, id string, body persistence.Submission) {
	t.Helper()
	ctx := t.Context()
	var seq int64
	var failed bool
	var finished time.Time
	var reason string
	if err := runs.DB.QueryRowContext(ctx, "SELECT outcome_event_seq,finished_at,outcome_reason,status='failed' FROM runs WHERE run_id=$1", id).Scan(&seq, &finished, &reason, &failed); err != nil {
		t.Fatal(err)
	}
	assertIsolated := func(t *testing.T) {
		t.Helper()
		accepted, err := runs.FindAccepted(ctx, "test:original", body)
		if err != nil || accepted.RunID != id {
			t.Errorf("release uncertainty hid original admission: %v", err)
		}
		page, err := runs.Timeline(ctx, id, 0, 100)
		if err != nil || page.Snapshot.Released != nil {
			t.Errorf("timeline reported release without proof: %v %v", page.Snapshot.Released, err)
		}
		if err := runs.CompleteTrafficRun(ctx, id, false, time.Now()); err == nil {
			t.Error("incomplete terminal proof acknowledged")
		}
		gate := &runtime.AdmissionGate{}
		if failed {
			if _, err := runs.RetrySource(ctx, id, ""); !errors.Is(err, persistence.ErrRetryBlocked) {
				t.Errorf("retry without release proof: %v", err)
			}
		}
		pending, err := gate.Refresh(ctx, runs)
		if err != nil || len(pending) != 1 || !pending[0].TerminalIncomplete {
			t.Errorf("expected isolation: %v %d", err, len(pending))
		}
		if _, err := gate.Acquire("next"); !errors.Is(err, runtime.ErrRecoveryPending) {
			t.Errorf("admission error %v", err)
		}
	}
	if !failed {
		t.Run("unfinished_attempt", func(t *testing.T) {
			_, err := runs.DB.ExecContext(ctx, `UPDATE attempts SET status='intent_recorded' WHERE run_id=$1`, id)
			proxyOK(t, err)
			defer func() {
				_, err := runs.DB.ExecContext(ctx, `UPDATE attempts SET status='reclaimed' WHERE run_id=$1`, id)
				proxyOK(t, err)
			}()
			assertIsolated(t)
		})
		t.Run("missing_reclaim_receipt", func(t *testing.T) {
			var receipt []byte
			var receiptSeq int64
			err := runs.DB.QueryRowContext(ctx, `SELECT seq,payload FROM run_events WHERE run_id=$1 AND kind='execution_receipt_recorded' AND payload#>>'{fact,snapshot,Reclaimed}'='true'`, id).Scan(&receiptSeq, &receipt)
			proxyOK(t, err)
			_, err = runs.DB.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{fact,snapshot,Reclaimed}','false') WHERE run_id=$1 AND seq=$2`, id, receiptSeq)
			proxyOK(t, err)
			defer func() {
				_, err := runs.DB.ExecContext(ctx, `UPDATE run_events SET payload=$3::jsonb WHERE run_id=$1 AND seq=$2`, id, receiptSeq, string(receipt))
				proxyOK(t, err)
			}()
			assertIsolated(t)
		})
	}
	for _, tc := range []struct{ name, change string }{
		{"missing_cleanup", `cleanup='{}'`},
		{"wrong_event", `outcome_event_seq=(SELECT min(seq) FROM run_events WHERE run_id=$1)`},
		{"missing_release", `slot_released_at=NULL`},
		{"early_release", `slot_released_at=finished_at-interval '1 second'`},
		{"wrong_reason", `outcome_reason='other'`},
		{"wrong_finish_time", `finished_at=finished_at-interval '1 second'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := runs.DB.ExecContext(ctx, "UPDATE runs SET "+tc.change+" WHERE run_id=$1", id); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := runs.DB.ExecContext(ctx, `UPDATE runs SET cleanup='{"reclaimed":true}',outcome_event_seq=$2,slot_released_at=$3,finished_at=$3,outcome_reason=$4 WHERE run_id=$1`, id, seq, finished, reason); err != nil {
					t.Error(err)
				}
			}()
			assertIsolated(t)
		})
	}
	if err := runs.CompleteTrafficRun(ctx, id, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	gate := &runtime.AdmissionGate{}
	if failed {
		if _, err := runs.RetrySource(ctx, id, ""); err != nil {
			t.Fatal(err)
		}
	}
	if pending, err := gate.Refresh(ctx, runs); err != nil || len(pending) != 0 {
		t.Fatalf("complete proof rejected: %v %d", err, len(pending))
	}
}

type shutdownAdmission struct {
	persistence.Runs
	cancel context.CancelFunc
}

func (s shutdownAdmission) Accept(ctx context.Context, a persistence.Admission) (persistence.AcceptedRun, error) {
	accepted, err := s.Runs.Accept(ctx, a)
	// The commit succeeded, but its acknowledgment reaches Runtime after SIGTERM.
	s.cancel()
	return accepted, err
}

func TestShutdownDuringAdmission(t *testing.T) {
	var calls atomic.Int32
	settings := harnessTestSettings(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	var original struct {
		ID string `json:"run_id"`
	}
	var body persistence.Submission
	if !t.Run("before_shutdown", func(t *testing.T) {
		_, db, err := configureService(t.Context(), settings, true)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		runs := persistence.Runs{DB: db}
		gate := &runtime.AdmissionGate{}
		if _, err := gate.Refresh(t.Context(), runs); err != nil {
			t.Fatal(err)
		}
		parent, cancel := context.WithCancel(t.Context())
		defer cancel()
		service, _, stop, err := assembleRecording(parent, runs, gate, settings, &startupRecovery{})
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		service.(*runtime.TrafficRuntime).Store = shutdownAdmission{runs, cancel}
		mux := http.NewServeMux()
		if err := transport.RegisterScenarios(mux, persistence.Scenarios{DB: db}, false); err != nil {
			t.Fatal(err)
		}
		if err := installPreview(mux, db, settings); err != nil {
			t.Fatal(err)
		}
		transport.RegisterRunSubmission(mux, service, false)
		plan := freezeHarnessTask(t, mux)
		body = persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}
		replayCall(t, mux, "runs", "test:late", body, 202, &original)
		replayCall(t, mux, "runs", "test:next", body, 503, nil)
	}) {
		return
	}
	h, db, err := configureService(t.Context(), settings, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer h.(*serviceWithShutdown).Shutdown()
	var repeat struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", "test:late", body, 202, &repeat)
	var closed bool
	err = db.QueryRowContext(t.Context(), `SELECT status='failed' AND outcome_reason='recovery_not_dispatched'
        AND slot_released_at IS NOT NULL AND NOT EXISTS(SELECT FROM attempts)
        AND (SELECT count(*) FROM runs)=1 FROM runs WHERE run_id=$1`, original.ID).Scan(&closed)
	if err != nil || !closed || repeat.ID != original.ID || calls.Load() != 0 {
		t.Fatalf("late admission: closed=%v calls=%d err=%v", closed, calls.Load(), err)
	}
}
