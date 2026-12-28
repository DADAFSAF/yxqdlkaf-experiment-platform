package runtime

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// A slow new submission must not prevent an existing Run from being
// recovered by key, or keep a disconnected caller queued for preflight.
func TestAdmissionDuringSlowPreflight(t *testing.T) {
	store := &uncertainStore{original: persistence.Admission{IdempotencyKey: "old:key", RunID: "saved"}}
	entered, release := make(chan struct{}), make(chan struct{})
	blocked := errors.New("no tools available")
	checks := 0
	parent, stop := context.WithCancel(t.Context())
	defer stop()
	r := TrafficRuntime{Parent: parent, Store: store, Plans: store, Generation: "g", Gate: &AdmissionGate{recovered: true},
		DeploymentPaused: func() (bool, error) { return false, nil },
		CheckPlan: func(context.Context, planner.Snapshot) error {
			checks++
			if checks == 1 {
				close(entered)
				<-release
			}
			return blocked
		},
	}
	request := persistence.Submission{PlanID: "plan", PlanDigest: "digest"}
	type result struct {
		run string
		err error
	}
	start := func(ctx context.Context, key string) <-chan result {
		ch := make(chan result, 1)
		go func() { run, err := r.Submit(ctx, key, request); ch <- result{run.RunID, err} }()
		return ch
	}
	first := start(t.Context(), "g:first")
	select {
	case <-entered:
	case got := <-first:
		t.Fatal(got)
	case <-time.After(2 * time.Second):
		t.Fatal("preflight not reached")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	lookup, waiting := start(t.Context(), "old:key"), start(ctx, "g:waiting")
	expect := func(ch <-chan result, run string, want error) {
		t.Helper()
		select {
		case got := <-ch:
			if got.run != run || !errors.Is(got.err, want) {
				t.Errorf("result=%+v want %q %v", got, run, want)
			}
		case <-time.After(time.Second):
			t.Errorf("blocked behind another submission: want %q %v", run, want)
		}
	}
	expect(lookup, "saved", nil)
	expect(waiting, "", context.DeadlineExceeded)
	shutdown := start(t.Context(), "g:shutdown")
	stop()
	expect(shutdown, "", ErrIntakePaused)
	close(release)
	expect(first, "", blocked)
	r.Shutdown()
	if checks != 1 || store.attempts != 0 || r.Gate.slot.Load() != nil {
		t.Fatalf("preflights=%d admissions=%d", checks, store.attempts)
	}
}

// Both requests initially miss. The second must repeat the lookup under
// serialization even if the first response is lost during commit.
func TestAdmissionSameKeyWhilePreflightBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &uncertainStore{}
		entered, release := make(chan struct{}), make(chan struct{})
		r := TrafficRuntime{Parent: t.Context(), Store: store, Plans: store, Generation: "g", Gate: &AdmissionGate{recovered: true},
			DeploymentPaused: func() (bool, error) { return false, nil },
			CheckPlan: func(context.Context, planner.Snapshot) error {
				close(entered)
				<-release
				return nil
			},
		}
		defer r.Shutdown()
		req := persistence.Submission{PlanID: "plan", PlanDigest: "digest"}
		first := make(chan error, 1)
		go func() {
			_, err := r.Submit(t.Context(), "g:one", req)
			first <- err
		}()
		<-entered
		var second persistence.AcceptedRun
		done := make(chan error, 1)
		go func() {
			var err error
			second, err = r.Submit(t.Context(), "g:one", req)
			done <- err
		}()
		synctest.Wait()
		close(release)
		if err := <-first; !errors.Is(err, persistence.ErrAdmissionCommitUnknown) {
			t.Fatalf("first commit not ambiguous: %v", err)
		}
		if err := <-done; err != nil || second.RunID == "" || second.RunID != store.original.RunID || store.attempts != 1 {
			t.Fatalf("same key produced %d admissions, run %q, err %v", store.attempts, second.RunID, err)
		}
		r.Shutdown()
		restarted := TrafficRuntime{Parent: t.Context(), Store: store, Generation: "new"}
		found, err := restarted.Submit(t.Context(), "g:one", req)
		if err != nil || found.RunID != second.RunID || store.attempts != 1 {
			t.Fatalf("original key after restart: %+v %v", found, err)
		}
	})
}

type admissionScanStore struct {
	*uncertainStore
	duringScan func()
}

func (s admissionScanStore) OpenTaskCases(context.Context) ([]persistence.TaskCase, error) {
	s.duringScan()
	return nil, nil
}

func (admissionScanStore) RecoveryAttempts(context.Context, string) ([]contract.RecoveryAttempt, error) {
	return nil, errors.New("unexpected recovery during admission")
}

func TestAdmissionRechecksAfterCaseScan(t *testing.T) {
	for _, mode := range []string{"pause", "client", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			parent, stop := context.WithCancel(t.Context())
			defer stop()
			client, cancel := context.WithCancel(t.Context())
			defer cancel()
			paused := false
			store := admissionScanStore{&uncertainStore{}, func() {
				switch mode {
				case "pause":
					paused = true
				case "client":
					cancel()
				case "shutdown":
					stop()
				}
			}}
			r := TrafficRuntime{Parent: parent, Store: store, Plans: store, Generation: "g", Gate: &AdmissionGate{recovered: true},
				DeploymentPaused: func() (bool, error) { return paused, nil },
				CheckPlan:        func(context.Context, planner.Snapshot) error { return nil },
			}
			defer r.Shutdown()
			_, err := r.Submit(client, "g:key", persistence.Submission{PlanID: "plan", PlanDigest: "digest"})
			want := ErrIntakePaused
			if mode == "client" {
				want = context.Canceled
			}
			if !errors.Is(err, want) || store.attempts != 0 || r.Gate.slot.Load() != nil {
				t.Fatalf("admission after %s: attempts=%d error=%v", mode, store.attempts, err)
			}
		})
	}
}
