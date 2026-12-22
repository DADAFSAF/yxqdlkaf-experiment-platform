package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

type loadTestJournal struct{ err error }

func (j *loadTestJournal) RecordLoadWindow(context.Context, contract.LoadObservation) error {
	return j.err
}

func TestLoadEvidenceAtPoolBoundary(t *testing.T) {
	for _, name := range []string{"exit", "stale", "interrupted", "missing", "dropped", "write failure", "expired source", "after claim"} {
		t.Run(name, func(t *testing.T) {
			now := time.Now().UTC()
			deadline := now.Add(time.Minute)
			g := testStartGate(t, deadline, func() time.Time { return now })
			defer g.Close()
			done := make(chan struct{})
			i := capability.HTTPLoadIntent{Source: contract.Ref{ID: "source", Version: "1"}, ToolVersion: "v1", Method: "GET", Endpoint: "https://fixture.invalid/path", Metric: "endpoint_request_starts", Curve: "constant-arrival-rate",
				Controls: capability.LoadControls{WindowMS: 500, StableMS: 1000, MaxAgeMS: 1200, DurationSeconds: 30, StopErrorBPS: 1000, MinStartsPerSecond: 5, IterationsPerSecond: 10, MaxVUs: 1}}
			body, _ := json.Marshal(i)
			op := contract.OperationIntent{RunID: "run", StepKey: "load", AttemptID: "a", OperationID: "o", Action: contract.ActionStart, Payload: body, RecordedAt: now, Deadline: now.Add(30 * time.Second)}
			if err := g.BindLoad(op, "fault", done); err != nil {
				t.Fatal(err)
			}
			_, source, err := capability.DecodeLoadStart(op)
			if err != nil {
				t.Fatal(err)
			}
			child := ConfirmedIntent{operation: contract.OperationIntent{RunID: "run", StepKey: "fault", AttemptID: "child", OperationID: "f", Action: contract.ActionStart, Deadline: deadline}}
			expectClosed := func() {
				t.Helper()
				if _, err := g.Authorize(child, "premature", time.Time{}); err == nil {
					t.Fatal("granted before stable")
				}
			}
			journal := &loadTestJournal{}
			next := func(starts, dropped int64, covered bool) bool {
				t.Helper()
				begin := now
				now = now.Add(500 * time.Millisecond)
				w := contract.LoadObservation{Origin: source, Start: begin, End: now, ReceivedAt: now, Starts: starts, Dropped: dropped, Covered: covered}
				ok, err := g.CommitLoad(t.Context(), journal, w)
				if !errors.Is(err, journal.err) {
					t.Fatal(err)
				}
				if journal.err == nil {
					if g.acceptLoad(w) {
						t.Fatal("duplicate counted")
					}
				}
				return ok
			}
			expectClosed()
			if next(3, 0, true) || next(2, 0, true) || next(3, 0, true) {
				t.Fatal("fractional rate or interrupted stability accepted")
			}
			expectClosed()
			if !next(3, 0, true) {
				t.Fatal("no readiness")
			}
			pending, err := g.Authorize(child, "waiting", time.Time{})
			if err != nil {
				t.Fatal(err)
			}
			launches := 0
			if name == "after claim" {
				if err := pending.Permit.Claim(t.Context(), pending.Identity()); err != nil {
					t.Fatal(err)
				}
				close(done)
				err = pending.Permit.(contract.LaunchBoundary).LaunchAtBoundary(t.Context(), pending.Identity(), func() error { launches++; return nil })
				if err == nil || launches != 0 {
					t.Fatal("launch crossed exit")
				}
				return
			}
			pool, err := executor.NewStartPool(1)
			if err != nil {
				t.Fatal(err)
			}
			paused, resume := make(chan struct{}), make(chan struct{})
			finished := make(chan error, 1)
			launch := func(context.Context) (executor.LaunchResult, error) {
				launches++
				return executor.LaunchResult{Delivery: contract.Dispatched, Handle: "once"}, nil
			}
			go func() {
				_, err := pool.Start(t.Context(), pending, func(context.Context) (executor.PreparedLaunch, error) {
					close(paused)
					<-resume
					return launch, nil
				})
				finished <- err
			}()
			select {
			case <-paused:
			case err := <-finished:
				t.Fatalf("pool returned early: %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("no preparation")
			}
			switch name {
			case "exit":
				close(done)
			case "stale":
				now = now.Add(1200 * time.Millisecond)
			case "interrupted":
				next(2, 0, true)
			case "missing":
				next(0, 0, false)
			case "dropped":
				next(3, 1, true)
			case "write failure":
				journal.err = errors.New("offline")
				next(3, 0, true)
			case "expired source":
				now = op.Deadline
			}
			if name == "interrupted" {
				if next(3, 0, true) || !next(3, 0, true) {
					t.Error("fresh stability not established")
				}
			}
			close(resume)
			if err := <-finished; err == nil || launches != 0 {
				t.Fatalf("old launch escaped: %d %v", launches, err)
			}
			if name != "interrupted" {
				return
			}
			extended := child
			extended.operation.Deadline = deadline.Add(time.Minute)
			if _, err := g.Authorize(extended, "extended", time.Time{}); err == nil {
				t.Fatal("extended budget")
			}
			fresh, err := g.Authorize(child, "renewed", time.Time{})
			if err != nil {
				t.Fatal(err)
			}
			_, err = pool.Start(t.Context(), fresh, func(context.Context) (executor.PreparedLaunch, error) { return launch, nil })
			if err != nil || launches != 1 {
				t.Fatalf("new launch: %d %v", launches, err)
			}
		})
	}
}

type pendingLoadWrite struct {
	entered chan struct{}
	resume  chan struct{}
}

func (j pendingLoadWrite) RecordLoadWindow(ctx context.Context, _ contract.LoadObservation) error {
	close(j.entered)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-j.resume:
		return nil
	}
}

func TestLoadLossRevokesBeforeWriteReturns(t *testing.T) {
	for _, name := range []string{"error_limit", "too_slow", "missing", "dropped", "invalid_counts"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			now := time.Now().UTC()
			deadline := now.Add(time.Minute)
			g := testStartGate(t, deadline, func() time.Time { return now })
			defer g.Close()
			payload, err := json.Marshal(capability.HTTPLoadIntent{Source: contract.Ref{ID: "meter", Version: "1"}, Method: "GET", Endpoint: "http://test.invalid", ToolVersion: "v1", Curve: "constant-arrival-rate", Metric: "endpoint_request_starts",
				Controls: capability.LoadControls{WindowMS: 500, StableMS: 500, MaxAgeMS: 10000, DurationSeconds: 30, MinStartsPerSecond: 2, IterationsPerSecond: 5, MaxVUs: 1, StopErrorBPS: 1000}})
			if err != nil {
				t.Fatal(err)
			}
			op := contract.OperationIntent{RunID: "run", StepKey: "load", AttemptID: "a", OperationID: "o", Action: contract.ActionStart, Payload: payload, RecordedAt: now.Add(-time.Second), Deadline: deadline}
			if err := g.BindLoad(op, "fault", make(chan struct{})); err != nil {
				t.Fatal(err)
			}
			_, origin, err := capability.DecodeLoadStart(op)
			if err != nil {
				t.Fatal(err)
			}
			good := contract.LoadObservation{Origin: origin, Start: now.Add(-time.Second), End: now.Add(-500 * time.Millisecond), ReceivedAt: now, Starts: 1, Covered: true, Responses: 11, Failed: 1}
			journal := &loadTestJournal{}
			if ready, err := g.CommitLoad(ctx, journal, good); !ready || err != nil {
				t.Fatalf("baseline %v %v", ready, err)
			}
			child := ConfirmedIntent{operation: contract.OperationIntent{RunID: "run", StepKey: "fault", AttemptID: "child", OperationID: "delay", Action: contract.ActionStart, Deadline: deadline}}
			call, err := g.Authorize(child, "original", time.Time{})
			if err != nil {
				t.Fatal(err)
			}
			if err := call.Permit.Claim(ctx, call.Identity()); err != nil {
				t.Fatal(err)
			}
			w := good
			w.Start, w.End = good.End, now
			switch name {
			case "error_limit":
				w.Responses = 10
			case "too_slow":
				w.Starts = 0
			case "missing":
				w.Covered = false
			case "dropped":
				w.Dropped = 1
			case "invalid_counts":
				w.Failed = 12
			}
			blocked := pendingLoadWrite{make(chan struct{}), make(chan struct{})}
			type outcome struct {
				ready bool
				err   error
			}
			result := make(chan outcome, 1)
			go func() { ready, err := g.CommitLoad(ctx, blocked, w); result <- outcome{ready, err} }()
			select {
			case <-blocked.entered:
			case <-ctx.Done():
				t.Fatal("window did not reach journal")
			}
			launches := 0
			launchErr := call.Permit.(contract.LaunchBoundary).LaunchAtBoundary(ctx, call.Identity(), func() error { launches++; return nil })
			close(blocked.resume)
			observed := <-result
			if observed.ready || launchErr == nil || launches != 0 {
				t.Fatalf("lost load evidence allowed launch while writing: launches=%d error=%v", launches, launchErr)
			}
			var expected error
			switch name {
			case "error_limit":
				expected = errLoadLimit
			case "invalid_counts":
				expected = errLoadObservation
			}
			if !errors.Is(observed.err, expected) {
				t.Fatalf("window returned %v, want %v", observed.err, expected)
			}
			if name == "error_limit" {
				now = now.Add(500 * time.Millisecond)
				good.Start, good.End, good.ReceivedAt = w.End, now, now
				if ready, _ := g.CommitLoad(ctx, journal, good); ready {
					t.Fatal("fresh traffic reopened a stopped intervention")
				}
			}
		})
	}
}
