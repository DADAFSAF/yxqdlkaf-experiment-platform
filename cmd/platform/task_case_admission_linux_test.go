package main

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func TestRetryCaseDuringPreflight(t *testing.T) {
	ctx := t.Context()
	calls := new(admissionCalls)
	task := admissionTask(t, calls, "FAIL")
	settings := config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, config.PreviewSettings{HTTPTasks: []config.HTTPTask{task}})}
	h, db := replayService(t, settings)
	p := freezeAdmissionTask(t, h)
	var source, prior, again struct {
		ID string `json:"run_id"`
	}
	body := map[string]string{"plan_id": p.ID, "plan_digest": p.Digest}
	replayCall(t, h, "runs", p.Generation+":source", body, 202, &source)
	if awaitReplay(t, h, source.ID).RunStatus != "failed" {
		t.Fatal("expected a released failure")
	}
	body["retry_of"] = source.ID
	replayCall(t, h, "runs", p.Generation+":prior", body, 202, &prior)
	awaitReplay(t, h, prior.ID)
	h.(*serviceWithShutdown).Shutdown()

	// Insert a real receipt between the first retry check and slot acquisition.
	// Keep the background checker stopped until both request keys are tested.
	gate := new(runtime.AdmissionGate)
	store := persistence.Runs{DB: db, HoldTarget: gate.HoldTarget}
	_, err := gate.Refresh(ctx, store)
	proxyOK(t, err)
	late := releasedTaskFact(t, db, source.ID)
	late.Snapshot = &contract.OperationSnapshot{RemoteStatus: "running"}
	late.ResultID = "after-preflight"
	checked := 0
	rt := &runtime.TrafficRuntime{Parent: ctx, Store: store, Plans: persistence.Plans{DB: db}, Gate: gate, Generation: p.Generation, DeploymentPaused: func() (bool, error) { return false, nil },
		CheckPlan: func(ctx context.Context, _ planner.Snapshot) error {
			checked++
			late.ObservedAt = time.Now()
			return store.RecordReceipt(ctx, late)
		}}
	defer rt.Shutdown()
	mux := http.NewServeMux()
	transport.RegisterRunSubmission(mux, rt, false)
	var problem struct{ Code string }
	replayCall(t, mux, "runs", p.Generation+":blocked", body, 409, &problem)
	if problem.Code != "retry_not_released" {
		t.Fatal(problem.Code)
	}
	replayCall(t, mux, "runs", p.Generation+":prior", body, 202, &again)
	var count int
	proxyOK(t, db.QueryRowContext(ctx, "SELECT count(*) FROM runs").Scan(&count))
	if count != 2 || checked != 1 || again.ID != prior.ID || calls.starts.Load() != 2 {
		t.Fatalf("runs=%d checked=%d prior=%s got=%s starts=%d", count, checked, prior.ID, again.ID, calls.starts.Load())
	}
}

func TestTaskCaseEscalation(t *testing.T) {
	ctx := t.Context()
	calls := new(admissionCalls)
	settings := admissionTaskSettings(t, calls)
	h, db := replayService(t, settings)
	p := freezeAdmissionTask(t, h)
	var source struct {
		ID string `json:"run_id"`
	}
	body := persistence.Submission{PlanID: p.ID, PlanDigest: p.Digest}
	replayCall(t, h, "runs", p.Generation+":prior", body, 202, &source)
	awaitReplay(t, h, source.ID)
	h.(*serviceWithShutdown).Shutdown()
	gate := new(runtime.AdmissionGate)
	store := persistence.Runs{DB: db, HoldTarget: gate.HoldTarget}
	_, err := gate.Refresh(ctx, store)
	proxyOK(t, err)
	late := releasedTaskFact(t, db, source.ID)
	late.Snapshot = &contract.OperationSnapshot{RemoteStatus: "running"}
	late.ResultID = "overlap"
	late.ObservedAt = time.Now()
	proxyOK(t, store.RecordReceipt(ctx, late))
	initial, err := store.OpenTaskCases(ctx)
	proxyOK(t, err)
	if len(initial) != 1 || initial[0].Confirmed {
		t.Fatalf("initial uncertainty lost %+v", initial)
	}

	// A case-bound delivery with an observation dating from before
	// the inspection cannot interrupt the owner or authorize a stop.
	stale := late
	stale.Call.RecoveryID = initial[0].ID
	stale.Call.CleanupDeadline = initial[0].Deadline
	stale.Call.RequestID = "late-history"
	stale.Call.Deadline = time.Now().Add(2 * time.Second)
	stale.ObservedAt = time.Now().Add(-time.Minute)
	proxyOK(t, store.RecordCall(ctx, stale.Call))
	proxyOK(t, store.RecordReceipt(ctx, stale))
	status, err := store.OpenTaskCases(ctx)
	proxyOK(t, err)
	if len(status) != 1 || status[0].Confirmed {
		t.Error("old observation confirmed a current impact")
	}
	stop := stale.Call
	stop.RequestID = "stop-from-history"
	stop.Action = contract.ActionStop
	if err := store.RecordCall(ctx, stop); !errors.Is(err, persistence.ErrReceiptConflict) {
		t.Fatalf("historical observation authorized stop: %v", err)
	}
	// A second read was actually issued after release. This evidence must
	// escalate the existing case, without replacing its budget or identity.
	late.Call.RequestID = "independent-check"
	late.Call.CleanupDeadline = time.Time{}
	late.Call.Deadline = time.Now().Add(time.Second)
	proxyOK(t, store.RecordCall(ctx, late.Call))
	late.ObservedAt = time.Now()
	late.ResultID = "running"
	proxyOK(t, store.RecordReceipt(ctx, late))
	late.ResultID = "redelivery"
	proxyOK(t, store.RecordReceipt(ctx, late))
	updated, err := store.OpenTaskCases(ctx)
	proxyOK(t, err)
	if len(updated) != 1 || !updated[0].Confirmed || updated[0].ID != initial[0].ID || !updated[0].Deadline.Equal(initial[0].Deadline) {
		t.Fatalf("fresh evidence lost or budget changed %+v", updated)
	}
	var count int
	proxyOK(t, db.QueryRowContext(ctx, "SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='task_recovery_confirmed'", source.ID).Scan(&count))
	if count != 1 {
		t.Fatalf("expected one confirmation, got %d", count)
	}
}

func TestTaskCaseActiveOwner(t *testing.T) {
	t.Run("same-target", func(t *testing.T) { checkActiveOwner(t, true) })
	t.Run("separate-target", func(t *testing.T) { checkActiveOwner(t, false) })
}
func checkActiveOwner(t *testing.T, conflict bool) {
	t.Helper()
	ctx := t.Context()
	var active, oldStopped, allowRelease atomic.Bool
	var original atomic.Value
	polling, stops := make(chan string, 1), make(chan string, 4)
	calls := new(admissionCalls)
	calls.running = func(id string) bool {
		if !active.Load() {
			return false
		}
		if id == original.Load().(string) {
			return !oldStopped.Load()
		}
		select {
		case polling <- id:
		default:
		}
		return !allowRelease.Load()
	}
	calls.onStop = func(id string) {
		if id == original.Load().(string) {
			oldStopped.Store(true)
		}
		select {
		case stops <- id:
		default:
			t.Error("repeated external stop")
		}
	}
	task, other := admissionTask(t, calls, "OK"), admissionTask(t, calls, "OK")
	other.Registration.ID = "separate"
	settings := config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, config.PreviewSettings{HTTPTasks: []config.HTTPTask{task, other}})}
	h, db := replayService(t, settings)
	p := freezeTaskWithTimeout(t, h, "fixture", 15)
	body := persistence.Submission{PlanID: p.ID, PlanDigest: p.Digest}
	var prior struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", p.Generation+":first", body, 202, &prior)
	awaitReplay(t, h, prior.ID)
	if !conflict {
		independent := freezeTaskWithTimeout(t, h, "separate", 15)
		body = persistence.Submission{PlanID: independent.ID, PlanDigest: independent.Digest}
	}
	h.(*serviceWithShutdown).Shutdown()

	gate := new(runtime.AdmissionGate)
	runs := persistence.Runs{DB: db}
	_, err := gate.Refresh(ctx, runs)
	proxyOK(t, err)
	service, _, stop, err := assembleRecording(ctx, runs, gate, settings, &startupRecovery{})
	proxyOK(t, err)
	defer stop()
	defer allowRelease.Store(true)
	rt := service.(*runtime.TrafficRuntime)
	store := rt.Store.(persistence.Runs)
	fact := releasedTaskFact(t, db, prior.ID)
	original.Store(fact.Call.Handle)
	active.Store(true)
	current, err := rt.Submit(ctx, p.Generation+":current", body)
	proxyOK(t, err)
	var owner string
	select {
	case owner = <-polling:
	case <-time.After(3 * time.Second):
		t.Fatal("current Run did not start")
	}
	if owner == fact.Call.Handle {
		t.Fatal("reused the old task")
	}

	// Inject a verified observation through the actual ledger. Hold B's
	// remote release until A has closed, even after B's stop was accepted.
	fact.Call.RequestID = "new-observation"
	fact.Call.Deadline = time.Now().Add(2 * time.Second)
	fact.Call.CleanupDeadline = time.Time{}
	proxyOK(t, store.RecordCall(ctx, fact.Call))
	fact.ResultID = "new-running"
	fact.Snapshot = &contract.OperationSnapshot{RemoteStatus: "running"}
	fact.ObservedAt = time.Now()
	proxyOK(t, store.RecordReceipt(ctx, fact))
	proxyOK(t, store.RecordReceipt(ctx, fact))
	reason := persistence.Cancellation{Reason: "verify prior run"}
	old, err := rt.Cancel(ctx, prior.ID, "old", reason)
	proxyOK(t, err)
	if !old.Terminal() || !old.OpenRecoveryCase {
		t.Fatalf("missing incident on terminal cancellation %+v", old)
	}
	select {
	case rt.Reviews.Wake <- struct{}{}:
	default:
	}
	seen := map[string]int{}
	wantStop, wantStatus, wantCode := 0, "completed", ""
	if conflict {
		wantStop, wantStatus, wantCode = 1, "failed", "dependency_lost"
	}
	for range 1 + wantStop {
		select {
		case id := <-stops:
			seen[id]++
		case <-time.After(4 * time.Second):
			t.Fatalf("missing stop, got %v", seen)
		}
	}
	if seen[owner] != wantStop || seen[fact.Call.Handle] != 1 {
		t.Fatalf("misdirected stops %v", seen)
	}
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		items, err := store.OpenTaskCases(ctx)
		proxyOK(t, err)
		if len(items) == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("old task stayed isolated after proven release")
		}
	}
	proxyOK(t, store.RecordReceipt(ctx, fact))
	closed, err := rt.Cancel(ctx, prior.ID, "old", reason)
	proxyOK(t, err)
	if closed.RequestID != old.RequestID || !closed.Terminal() || closed.OpenRecoveryCase {
		t.Fatalf("stale cancellation %+v", closed)
	}
	if _, err := rt.Submit(ctx, p.Generation+":busy", body); err != runtime.ErrRunSlotBusy {
		t.Fatalf("old case changed slot ownership: %v", err)
	}
	allowRelease.Store(true)
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		page, err := store.Timeline(ctx, current.RunID, 0, 100)
		proxyOK(t, err)
		if page.Snapshot.Released != nil {
			if page.Snapshot.Status != wantStatus || page.Snapshot.Steps[0].ErrorCode != wantCode || len(stops) != 0 || calls.starts.Load() != 2 {
				t.Fatalf("wrong cleanup %+v starts=%d extra stops=%d", page.Snapshot, calls.starts.Load(), len(stops))
			}
			break
		}
		if time.Now().After(end) {
			t.Fatalf("new owner did not finish %+v", page.Snapshot)
		}
	}
}
