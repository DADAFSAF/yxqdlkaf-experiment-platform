package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestResetPermitOnlyEntersOnce(t *testing.T) {
	id := contract.StartIdentity{RequestID: "original", Deadline: time.Now().Add(time.Minute)}
	ctx := t.Context()
	other := id
	other.RequestID = "retry"
	n := 0
	p := resetPermit{id: id, ctx: ctx, verify: func(context.Context) error { n++; return nil }}
	entered := 0
	send := func() error { entered++; return nil }
	if p.LaunchAtBoundary(ctx, id, send) == nil || p.Claim(ctx, other) == nil || p.Claim(ctx, id) != nil ||
		p.LaunchAtBoundary(ctx, other, send) == nil || p.LaunchAtBoundary(ctx, id, send) != nil ||
		p.LaunchAtBoundary(ctx, id, send) == nil || p.Claim(ctx, id) == nil || entered != 1 || n != 2 {
		t.Fatalf("entered=%d verified=%d", entered, n)
	}
}

func TestResetPermitShutdownDuringFinalCheck(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	id := contract.StartIdentity{RequestID: "original", Deadline: time.Now().Add(time.Minute)}
	p := resetPermit{id: id, ctx: ctx, verify: func(context.Context) error { return nil }}
	if err := p.Claim(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	p.verify = func(context.Context) error { stop(); return nil }
	if p.LaunchAtBoundary(t.Context(), id, func() error { t.Fatal("late reset"); return nil }) == nil {
		t.Fatal("accepted withdrawn permit")
	}
}

func TestFreshMount(t *testing.T) {
	issued := time.Now().UTC()
	observed := issued.Add(time.Second)
	for _, tc := range []struct {
		at     time.Time
		health string
		valid  bool
	}{
		{issued.Add(-time.Second), "healthy", false},
		{issued, "healthy", false},
		{observed.Add(time.Second), "healthy", false},
		{observed, "attention", false},
		{observed, "healthy", true},
	} {
		if freshMount(contract.MountObservation{RootLVM: true, CheckedAt: tc.at, Health: tc.health}, issued, observed) != tc.valid {
			t.Fatalf("wrong freshness result for %+v", tc)
		}
	}
}
