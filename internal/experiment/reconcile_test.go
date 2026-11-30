package experiment

import (
	"context"
	"net/http"
	"testing"
	"time"
)

type testFixture struct {
	status      int
	enableCalls int
}

func (f *testFixture) Probe(context.Context) (int, error) { return f.status, nil }
func (f *testFixture) Enable(string, time.Duration) error { f.enableCalls++; return nil }
func (*testFixture) Disable(string) error                 { return nil }

func TestRestartRequiresObservedRecoveryBeforeReleasingSlot(t *testing.T) {
	dir := t.TempDir()
	original := Run{
		ID:         "00000000000000000000000000000001",
		Parameters: Parameters{FixtureTarget, HTTP503, 500, 500, 1000},
		Status:     injected,
		StartedAt:  time.Now().UTC(),
		RuleIntent: true,
		Cleanup:    "pending",
		Injection:  &Evidence{ExpectedStatus: 503, ActualStatus: 503},
	}
	if err := saveRun(dir, original); err != nil {
		t.Fatal(err)
	}
	fixture := &testFixture{status: http.StatusServiceUnavailable}
	if _, err := Open(context.Background(), dir, fixture); err == nil {
		t.Fatal("expected restart to block while recovery remains unverified")
	}
	persisted, err := readRun(dir, original.ID)
	if err != nil || persisted.FinishedAt != nil || persisted.Cleanup != "pending" {
		t.Fatalf("uncertain cleanup was modified: %+v, %v", persisted, err)
	}
	fixture.status = http.StatusOK
	service, err := Open(context.Background(), dir, fixture)
	if err != nil {
		t.Fatal(err)
	}
	run, err := service.Get(original.ID)
	if err != nil || run.Status != interrupted || run.Cleanup != "verified" || run.Recovery == nil || !run.Recovery.passed() || fixture.enableCalls != 0 {
		t.Fatalf("unexpected recovered run: %+v, %v", run, err)
	}
}

// changingFixture returns 200 for preliminary readiness, then fails the worker baseline.
type changingFixture struct {
	testFixture
	probes int
}

func (f *changingFixture) Probe(context.Context) (int, error) {
	f.probes++
	if f.probes == 1 {
		return http.StatusOK, nil
	}
	return http.StatusInternalServerError, nil
}

func TestFailedBaselineCannotEnableRule(t *testing.T) {
	fixture := &changingFixture{}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	service, err := Open(ctx, t.TempDir(), fixture)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := service.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	started, err := service.Start(ctx, Parameters{FixtureTarget, HTTP503, 500, 500, 1000})
	if err != nil {
		t.Fatal(err)
	}
	for {
		run, err := service.Get(started.ID)
		if err != nil {
			t.Fatal(err)
		}
		if run.FinishedAt != nil {
			if run.Status != failed || run.RuleIntent || run.Injection != nil ||
				run.Baseline == nil || run.Baseline.ActualStatus != 500 || fixture.enableCalls != 0 {
				t.Fatalf("failed baseline produced an unexpected result: %+v", run)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}
