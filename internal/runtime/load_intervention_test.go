package runtime

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// A stale or overlapping window must never be promoted by a new interval,
// even if the same operation later reaches the stability threshold again.
func TestLoadRecoveryCoverage(t *testing.T) {
	now := time.Now().UTC()
	g := testStartGate(t, now.Add(time.Minute), func() time.Time { return now })
	defer g.Close()
	done := make(chan struct{})
	width := time.Second
	g.load = &loadDependency{child: "delay", done: done, width: width, age: 3 * width, stable: width, deadline: now.Add(time.Minute), minStarts: 1, stopErrorBPS: 1000}
	push := func(starts int64) bool {
		w := contract.LoadObservation{Start: now, End: now.Add(width), ReceivedAt: now.Add(width), Covered: true, Starts: starts}
		now = w.End
		return g.acceptLoad(w)
	}
	if !push(1) {
		t.Fatal("missing initial window")
	}
	live, ok := g.currentInterval("delay")
	if !ok {
		t.Fatal("no stable interval")
	}
	removed := now.Add(width / 2)
	// Ignore both the window that straddles the commit and an interval
	// that ends before two complete post-commit windows exist.
	if !push(1) || !push(1) {
		t.Fatal("continuity lost")
	}
	if !now.Add(-2 * width).Before(removed) {
		t.Fatal("fixture no longer overlaps commit")
	}
	if !push(1) {
		t.Fatal("no third window")
	}
	if end, ok := g.recoveryCoverage(t.Context(), live, removed, 2*width); !ok || !end.Equal(now) {
		t.Fatalf("wrong recovery boundary %v", end)
	}
	originalEnd := now
	if push(0) || !push(1) {
		t.Fatal("expected loss and renewed qualification")
	}
	if !live.end.Equal(originalEnd) || !live.start.Equal(originalEnd.Add(-4*width)) {
		t.Fatal("evidence crossed a gap into the next stable interval")
	}
	if _, ok := g.recoveryCoverage(t.Context(), live, removed, width); ok {
		t.Fatal("resurrected original interval")
	}
	fresh, ok := g.currentInterval("delay")
	if !ok {
		t.Fatal("missing replacement interval")
	}
	close(done)
	if _, ok := g.recoveryCoverage(t.Context(), fresh, removed, width); ok {
		t.Fatal("exit allowed late recovery")
	}
}

func TestLoadRecoveryWaitsForCompleteWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		g := testStartGate(t, now.Add(time.Minute), time.Now)
		defer g.Close()
		g.load = &loadDependency{child: "delay", done: make(chan struct{}), width: time.Second, age: 3 * time.Second,
			stable: time.Second, deadline: now.Add(time.Minute), minStarts: 1}
		push := func() {
			end := time.Now()
			if !g.acceptLoad(contract.LoadObservation{Start: end.Add(-time.Second), End: end, ReceivedAt: end, Covered: true, Starts: 1}) {
				t.Fatal("missing window")
			}
		}
		push()
		live, ok := g.currentInterval("delay")
		if !ok {
			t.Fatal("no stable interval")
		}
		result := make(chan time.Time, 1)
		go func() {
			end, _ := g.recoveryCoverage(t.Context(), live, now.Add(-time.Millisecond), time.Second)
			result <- end
		}()
		synctest.Wait()
		select {
		case <-result:
			t.Fatal("overlap with cleanup was counted")
		default:
		}
		time.Sleep(time.Second) // advance only the virtual clock
		push()
		if end := <-result; !end.Equal(time.Now()) {
			t.Fatal("missed first complete window")
		}
	})
}
