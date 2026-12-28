package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type caseList struct {
	taskCaseSource
	read func() []persistence.TaskCase
}

func (s caseList) OpenTaskCases(context.Context) ([]persistence.TaskCase, error) {
	return s.read(), nil
}

func TestTaskCaseGate(t *testing.T) {
	for _, phase := range []string{"before-claim", "after-claim", "after-launch", "before-attach", "unrelated"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			g := new(AdmissionGate)
			if _, err := g.Refresh(ctx, recoveryReader(noRecovery)); err != nil {
				t.Fatal(err)
			}
			item := persistence.TaskCase{Run: "A", ID: "first", Target: planner.TargetIdentity{Authority: "test", ResourceID: "one", Revision: "1"}}
			target := item.Target
			target.Revision = "2"
			if phase == "unrelated" {
				target.ResourceID = "two"
			}
			steps := []planner.ExecutionStep{{Target: target}}
			slot, err := g.acquire("B", "", steps)
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(time.Minute)
			gate := testStartGate(t, deadline, nil)
			call := authorizeStart(t, gate, "step", "request", deadline, time.Time{})
			aborts, launches := 0, 0
			abort := func() { aborts++; gate.Close() }
			if phase != "before-attach" {
				g.attach(slot, abort)
			}
			claim := func() error { return call.Permit.Claim(ctx, call.Identity()) }
			launch := func() error {
				return call.Permit.(contract.LaunchBoundary).LaunchAtBoundary(ctx, call.Identity(), func() error { launches++; return nil })
			}
			g.HoldTarget(item)()
			if aborts != 0 {
				t.Fatal("unsequenced reply interrupted B")
			}
			if phase == "after-claim" || phase == "after-launch" || phase == "unrelated" {
				if err := claim(); err != nil {
					t.Fatal(err)
				}
			}
			if phase == "after-launch" {
				if err := launch(); err != nil {
					t.Fatal(err)
				}
			}
			item.Confirmed = true
			g.HoldTarget(item)()
			if phase == "before-attach" {
				g.attach(slot, abort)
			}
			g.HoldTarget(item)()
			switch phase {
			case "before-claim", "before-attach":
				if err := claim(); !errors.Is(err, ErrLaunchClosed) {
					t.Fatalf("claimed after isolation: %v", err)
				}
			case "after-claim":
				if err := launch(); !errors.Is(err, ErrLaunchClosed) {
					t.Fatalf("launched after isolation: %v", err)
				}
			case "unrelated":
				if err := launch(); err != nil {
					t.Fatal(err)
				}
			}
			if (phase == "unrelated" && aborts != 0) || (phase != "unrelated" && aborts != 1) ||
				((phase == "after-launch" || phase == "unrelated") != (launches == 1)) || !g.ReleaseConfirmed(slot) || g.ReleaseConfirmed(slot) {
				t.Fatalf("lost B ownership or wrong boundary: aborted=%d launched=%d", aborts, launches)
			}
			other := item
			other.ID = "second"
			other.Run = "C"
			// A stale empty read, including a lost close reply, cannot drop C.
			stale := caseList{read: func() []persistence.TaskCase { g.HoldTarget(other)(); return nil }}
			if _, err := g.syncCases(ctx, stale); !errors.Is(err, ErrRecoveryPending) {
				t.Fatalf("stale scope read: %v", err)
			}
			cases := []persistence.TaskCase{other}
			source := caseList{read: func() []persistence.TaskCase { return cases }}
			for i := 0; i < 2; i++ {
				if _, err := g.acquire("blocked", "", []planner.ExecutionStep{{Target: item.Target}}); !errors.Is(err, ErrRecoveryPending) {
					t.Fatalf("missing hold %d: %v", i, err)
				}
				if _, err := g.syncCases(ctx, source); err != nil {
					t.Fatal(err)
				}
				cases = nil
			}
			if _, err := g.acquire("allowed", "", steps); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTaskCaseScanIsolation(t *testing.T) {
	ctx := t.Context()
	item := persistence.TaskCase{ID: "isolation", Run: "A", Target: planner.TargetIdentity{Authority: "test", ResourceID: "one", Revision: "1"}}
	t.Run("worker-snapshot", func(t *testing.T) {
		g := &AdmissionGate{recovered: true}
		list, err := g.syncCases(ctx, caseList{read: func() []persistence.TaskCase { return []persistence.TaskCase{item} }})
		if err != nil {
			t.Fatal(err)
		}
		updated := item
		updated.Confirmed = true
		g.HoldTarget(updated)()
		if list[0].Confirmed {
			t.Fatal("receipt rewrote the review worker's snapshot")
		}
	})
	for _, mode := range []string{"cancel", "deadline"} {
		t.Run("discard-"+mode, func(t *testing.T) {
			g := &AdmissionGate{recovered: true, cases: []persistence.TaskCase{item}}
			var readCtx context.Context
			var cancel context.CancelFunc
			if mode == "deadline" {
				readCtx, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
			} else {
				readCtx, cancel = context.WithCancel(ctx)
			}
			defer cancel()
			_, err := g.syncCases(readCtx, caseList{read: func() []persistence.TaskCase { cancel(); return nil }})
			if !errors.Is(err, readCtx.Err()) || len(g.cases) != 1 || g.appliedRead != 0 {
				t.Fatalf("interrupted read changed hold: %+v %v", g.cases, err)
			}
		})
	}
	t.Run("closed-before-new-owner", func(t *testing.T) {
		g := &AdmissionGate{recovered: true}
		opened := item
		opened.Confirmed = true
		// Delay the worker's stale read until a new submission sees closure
		// and has already claimed the target. The old result cannot stop it.
		stale := caseList{read: func() []persistence.TaskCase {
			if _, err := g.syncCases(ctx, caseList{read: func() []persistence.TaskCase { return nil }}); err != nil {
				t.Fatal(err)
			}
			slot, err := g.acquire("B", "", []planner.ExecutionStep{{Target: item.Target}})
			if err != nil {
				t.Fatal(err)
			}
			g.attach(slot, func() { t.Error("a closed case interrupted the new owner") })
			return []persistence.TaskCase{opened}
		}}
		results, err := g.syncCases(ctx, stale)
		if err != nil || len(results) != 0 || len(g.cases) != 0 {
			t.Fatalf("closed case restored: %+v %v", results, err)
		}
	})
}
