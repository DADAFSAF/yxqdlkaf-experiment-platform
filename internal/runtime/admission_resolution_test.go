package runtime

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type uncertainStore struct {
	TrafficStore
	expired   bool
	attempts  int
	original  persistence.Admission
	read      chan persistence.Admission
	reply     chan error
	stopped   bool
	steps     []persistence.TrafficCompletion
	completed int
}

func (s *uncertainStore) Find(context.Context, string) (planner.Snapshot, error) {
	return planner.Snapshot{PlanRef: planner.PlanRef{ID: "plan", Digest: "digest", Generation: "g"}, Execution: planner.Execution{Steps: []planner.ExecutionStep{{ID: "step", Capability: contract.Ref{ID: "traffic.http.record", Version: "v1"}, AdapterContract: contract.Ref{ID: "http-traffic-record", Version: "v1"}, BudgetMS: 1000}}}}, nil
}

func (s *uncertainStore) FindAccepted(_ context.Context, key string, _ persistence.Submission) (persistence.AcceptedRun, error) {
	if key == s.original.IdempotencyKey {
		return persistence.AcceptedRun{RunID: s.original.RunID}, nil
	}
	return persistence.AcceptedRun{}, sql.ErrNoRows
}

func (s *uncertainStore) Accept(_ context.Context, a persistence.Admission) (persistence.AcceptedRun, error) {
	s.attempts++
	s.original = a
	return persistence.AcceptedRun{}, &persistence.UnconfirmedAdmission{TransactionID: "123", Cause: sql.ErrNoRows}
}

func (s *uncertainStore) ResolveAdmission(ctx context.Context, a persistence.Admission, xid string) (persistence.AcceptedRun, error) {
	if xid != "123" {
		return persistence.AcceptedRun{}, errors.New("wrong transaction")
	}
	deadline := a.AcceptedAt.Add(time.Minute)
	if s.expired {
		deadline = a.AcceptedAt.Add(-time.Second)
	}
	result := persistence.AcceptedRun{RunID: a.RunID, RequestID: a.RequestID, Status: "accepted", Deadline: deadline, StopRequested: s.stopped}
	select {
	case s.read <- a:
	case <-ctx.Done():
		return persistence.AcceptedRun{}, ctx.Err()
	}
	select {
	case err := <-s.reply:
		return result, err
	case <-ctx.Done():
		return persistence.AcceptedRun{}, ctx.Err()
	}
}

func (s *uncertainStore) RequestCancellation(_ context.Context, run, key, id string, _ persistence.Cancellation, allowed bool) (persistence.CancelResult, error) {
	if !allowed {
		return persistence.CancelResult{}, persistence.ErrNoLiveStop
	}
	s.stopped = true
	return persistence.CancelResult{RunID: run, StopRequested: true}, nil
}

func (s *uncertainStore) CompleteTrafficStep(_ context.Context, c persistence.TrafficCompletion) error {
	s.steps = append(s.steps, c)
	return nil
}

func (s *uncertainStore) CompleteTrafficRun(context.Context, string, bool, time.Time) error {
	s.completed++
	return nil
}

func TestAdmissionResolution(t *testing.T) {
	for _, mode := range []string{"aborted", "expired", "cancelled", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			s := &uncertainStore{expired: mode == "expired", read: make(chan persistence.Admission), reply: make(chan error, 1)}
			paused := false
			r := &TrafficRuntime{DeploymentPaused: func() (bool, error) { return paused, nil }, Parent: t.Context(), Gate: &AdmissionGate{recovered: true}, Store: s, Plans: s, Generation: "g", CheckPlan: func(context.Context, planner.Snapshot) error { return nil }}
			defer r.Shutdown()
			request := persistence.Submission{PlanID: "plan", PlanDigest: "digest"}
			client, disconnect := context.WithCancel(t.Context())
			_, err := r.Submit(client, "g:first", request)
			disconnect()
			if !errors.Is(err, persistence.ErrAdmissionCommitUnknown) {
				t.Fatal(err)
			}
			wait := func() {
				t.Helper()
				select {
				case a := <-s.read:
					if a != s.original {
						t.Fatal("candidate changed")
					}
				case <-time.After(2 * time.Second):
					t.Fatal("missing resolution")
				}
			}
			wait()
			paused = true
			if info, err := r.IntakeStatus(); err != nil || !info.Paused || info.PauseConfirmed || !info.AdmissionPending {
				t.Fatalf("premature pause confirmation: %+v %v", info, err)
			}
			s.reply <- sql.ErrNoRows
			wait()
			if _, err := r.Submit(t.Context(), "g:next", request); !errors.Is(err, ErrRecoveryPending) {
				t.Fatal(err)
			}
			if mode == "shutdown" {
				r.Shutdown()
				if s.completed != 0 {
					t.Fatal("shutdown ran pending work")
				}
				return
			}
			pending := r.pending
			if mode == "aborted" {
				s.reply <- persistence.ErrAdmissionRolledBack
			} else {
				found, err := r.Submit(t.Context(), "g:first", request)
				if err != nil || found.RunID != s.original.RunID {
					t.Fatal(found, err)
				}
				if mode == "cancelled" {
					if _, err := r.Cancel(t.Context(), found.RunID, "cancel", persistence.Cancellation{Reason: "stop"}); err != nil {
						t.Fatal(err)
					}
					s.reply <- nil
					wait()
				}
				s.reply <- nil
			}
			done := make(chan struct{})
			go func() { r.workers.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("unresolved admission")
			}
			if info, err := r.IntakeStatus(); err != nil || !info.PauseConfirmed || info.AdmissionPending {
				t.Fatalf("pause not confirmed after resolution: %+v %v", info, err)
			}
			if s.attempts != 1 || r.Gate.slot.Load() != nil {
				t.Fatal("unexpected acceptance count or held slot")
			}
			if mode == "aborted" {
				if s.completed != 0 {
					t.Fatal("rolled back Run executed")
				}
				next, err := r.Gate.Acquire("next")
				if err != nil {
					t.Fatal(err)
				}
				r.finishAdmission(pending, 0, persistence.AcceptedRun{}, persistence.ErrAdmissionRolledBack, planner.Snapshot{})
				if r.Gate.slot.Load() != next {
					t.Fatal("late rollback released next owner")
				}
				return
			}
			want := "deadline_exceeded"
			if mode == "cancelled" {
				want = "run_cancelled"
			}
			if s.completed != 1 || len(s.steps) != 1 || s.steps[0].FailureCode != want || s.steps[0].AttemptID != "" {
				t.Fatalf("unexpected completion: %+v", s.steps)
			}
		})
	}
}

func TestPauseAfterPreflightBlocksFinalAdmission(t *testing.T) {
	store := &uncertainStore{}
	entered, resume := make(chan struct{}), make(chan struct{})
	paused := false
	r := TrafficRuntime{Parent: t.Context(), Store: store, Plans: store, Generation: "g", Gate: &AdmissionGate{recovered: true},
		DeploymentPaused: func() (bool, error) { return paused, nil },
		CheckPlan:        func(context.Context, planner.Snapshot) error { close(entered); <-resume; return nil }}
	done := make(chan error, 1)
	go func() {
		_, err := r.Submit(t.Context(), "g:one", persistence.Submission{PlanID: "plan", PlanDigest: "digest"})
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("preflight not reached")
	}
	paused = true
	info, err := r.IntakeStatus()
	close(resume)
	if err != nil || !info.PauseConfirmed {
		t.Fatalf("pause not confirmed: %+v %v", info, err)
	}
	if err := <-done; !errors.Is(err, ErrIntakePaused) || store.attempts != 0 || r.Gate.slot.Load() != nil {
		t.Fatalf("admitted after pause: attempts=%d error=%v", store.attempts, err)
	}
}

func TestAdmissionGateBeforePreflight(t *testing.T) {
	store := &uncertainStore{original: persistence.Admission{IdempotencyKey: "old:accepted", RunID: "prior"}}
	gate := &AdmissionGate{}
	calls := 0
	preflightErr := errors.New("tool unavailable")
	r := TrafficRuntime{Parent: t.Context(), Store: store, Plans: store, Generation: "g", Gate: gate,
		DeploymentPaused: func() (bool, error) { return false, nil },
		CheckPlan:        func(context.Context, planner.Snapshot) error { calls++; return preflightErr }}
	request := persistence.Submission{PlanID: "plan", PlanDigest: "digest"}
	check := func(key string, want error, checks int) {
		t.Helper()
		run, err := r.Submit(t.Context(), key, request)
		if !errors.Is(err, want) || (want == nil && run.RunID != "prior") || calls != checks || store.attempts != 0 || gate.slot.Load() != nil {
			t.Fatalf("key=%q run=%q err=%v checks=%d commits=%d", key, run.RunID, err, calls, store.attempts)
		}
	}
	check("g:retry", ErrRecoveryPending, 0)
	gate.SetPaused(true)
	check("old:accepted", nil, 0)
	check("old:new", ErrSubmissionGeneration, 0)
	r.Generation = "new"
	check("new:stale", ErrPlanGeneration, 0)
	r.Generation = "g"
	check("g:retry", ErrIntakePaused, 0)
	gate.SetPaused(false)
	if _, err := gate.Refresh(t.Context(), recoveryReader(noRecovery)); err != nil {
		t.Fatal(err)
	}
	check("g:retry", preflightErr, 1)
	r.CheckPlan = func(context.Context, planner.Snapshot) error {
		calls++
		gate.Invalidate()
		return nil
	}
	check("g:retry", ErrRecoveryPending, 2)
	check("g:retry", ErrRecoveryPending, 2)
}
