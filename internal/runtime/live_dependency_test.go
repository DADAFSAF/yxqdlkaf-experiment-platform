package runtime

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLivePermission(t *testing.T) {
	for _, mode := range []string{"expired", "claimed", "gap", "renewed", "late"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Now()
			end := now.Add(time.Hour)
			g := testStartGate(t, end, func() time.Time { return now })
			if err := g.bindLive(t.Context(), "parent", "child"); err != nil {
				t.Fatal(err)
			}
			defer g.disposeLive()
			until := now.Add(time.Minute)
			g.observeLive("parent", until)
			child := g.workerContext(t.Context(), "child")
			c := authorizeStart(t, g, "child", "req", end, time.Time{})
			if mode == "claimed" {
				if err := c.Permit.Claim(t.Context(), c.Identity()); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "renewed" {
				g.observeLive("parent", end)
			}
			if mode == "gap" {
				g.observeLive("parent", time.Time{})
				g.observeLive("parent", end)
			}
			now = until
			if mode == "late" {
				g.observeLive("parent", end)
			}
			if mode == "claimed" {
				if err := c.Permit.(*startPermit).LaunchAtBoundary(t.Context(), c.Identity(), func() error { t.Fatal("expired launch"); return nil }); !errors.Is(err, ErrLaunchExpired) {
					t.Fatal(err)
				}
			} else {
				err := c.Permit.Claim(t.Context(), c.Identity())
				if mode == "renewed" {
					if err != nil || child.Err() != nil {
						t.Fatal("valid renewal blocked", err)
					}
					return
				}
				if err == nil {
					t.Fatal("old request claimed")
				}
			}
			if !errors.Is(context.Cause(child), errDependencyLost) {
				t.Fatal("missing loss signal")
			}
			select {
			case <-c.Permit.Done():
			default:
				t.Fatal("waiter not woken")
			}
		})
	}
}

func TestLiveExpiryWakesWaiter(t *testing.T) {
	end := time.Now().Add(time.Minute)
	g := testStartGate(t, end, nil)
	if err := g.bindLive(t.Context(), "parent", "child"); err != nil {
		t.Fatal(err)
	}
	defer g.disposeLive()
	g.observeLive("parent", time.Now().Add(100*time.Millisecond))
	c := authorizeStart(t, g, "child", "req", end, time.Time{})
	select {
	case <-c.Permit.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("expiry did not wake waiter")
	}
}
