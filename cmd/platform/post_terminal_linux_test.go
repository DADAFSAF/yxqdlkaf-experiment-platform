package main

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func releasedTaskFact(t *testing.T, db *sql.DB, id string) contract.ReceiptFact {
	t.Helper()
	var raw []byte
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT payload->'fact' FROM run_events WHERE run_id=$1 AND kind='execution_receipt_recorded' AND payload#>>'{fact,snapshot,Reclaimed}'='true'`, id).Scan(&raw))
	var released contract.ReceiptFact
	proxyOK(t, json.Unmarshal(raw, &released))
	return released
}

func TestTaskAfterTerminal(t *testing.T) {
	ctx := t.Context()
	calls := new(admissionCalls)
	stops := make(chan string, 4)
	calls.onStop = func(id string) { stops <- id; calls.hold.Store(false) }
	settings := admissionTaskSettings(t, calls)
	h, db := replayService(t, settings)
	plan := freezeAdmissionTask(t, h)
	var run struct {
		ID string `json:"run_id"`
	}
	submit := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
	replayCall(t, h, "runs", plan.Generation+":original", submit, 202, &run)
	report := awaitReplay(t, h, run.ID)
	path := "runs/" + run.ID
	store := persistence.Runs{DB: db}
	released := releasedTaskFact(t, db, run.ID)
	h.(*serviceWithShutdown).Shutdown()
	// A second delivery of the release, then a running observation already
	// known to predate the release inspection. Neither opens a case.
	proxyOK(t, store.RecordReceipt(ctx, released))
	late := released
	late.Snapshot = &contract.OperationSnapshot{RemoteStatus: "running"}
	late.ResultID = "earlier"
	late.ObservedAt = late.ObservedAt.Add(-time.Minute)
	proxyOK(t, store.RecordReceipt(ctx, late))
	check := func(total, open int) {
		t.Helper()
		var n, m int
		proxyOK(t, db.QueryRowContext(ctx, "SELECT count(*),count(*) FILTER (WHERE closed_at IS NULL) FROM run_recovery_cases WHERE run_id=$1", run.ID).Scan(&n, &m))
		if n != total || m != open {
			t.Fatalf("cases total=%d open=%d want %d/%d", n, m, total, open)
		}
	}
	check(0, 0)
	late.ResultID = "unsequenced"
	late.ObservedAt = time.Now()
	proxyOK(t, store.RecordReceipt(ctx, late))
	proxyOK(t, store.RecordReceipt(ctx, late))
	check(1, 1)
	// The old Run is still terminal, with a separately open recovery case.
	cancel, err := store.RequestCancellation(ctx, run.ID, "cancel-old", "cancel-old", persistence.Cancellation{Reason: "check"}, false)
	proxyOK(t, err)
	if !cancel.Terminal() || !cancel.OpenRecoveryCase {
		t.Fatalf("cancel lost original state %+v", cancel)
	}
	calls.hold.Store(true)
	restored, reopened, err := configureService(ctx, settings, false)
	proxyOK(t, err)
	defer reopened.Close()
	defer restored.(*serviceWithShutdown).Shutdown()
	select {
	case id := <-stops:
		if id != released.Call.Handle {
			t.Fatalf("wrong operation stopped %q", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("post-terminal check did not stop the original task")
	}
	var view persistence.RunSnapshot
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		replayCall(t, restored, path, "", nil, 200, &view)
		if !view.OpenCase {
			break
		}
	}
	check(1, 0)
	if view.Status != "completed" || view.Released == nil || calls.starts.Load() != 1 || len(stops) != 0 {
		t.Fatalf("release=%v status=%s starts=%d extra stops=%d", view.Released, view.Status, calls.starts.Load(), len(stops))
	}
	proxyOK(t, store.RecordReceipt(ctx, late))
	late.ResultID = "redelivery"
	proxyOK(t, store.RecordReceipt(ctx, late))
	check(1, 0)
	if after := awaitReplay(t, restored, run.ID); !reflect.DeepEqual(report, after) {
		t.Fatal("late evidence changed original report")
	}
	restored.(*serviceWithShutdown).Shutdown()
	late.Call.RequestID = "new-read"
	late.Call.CleanupDeadline = time.Time{}
	late.Call.Deadline = time.Now().Add(time.Second)
	proxyOK(t, store.RecordCall(ctx, late.Call))
	late.ResultID = "fresh"
	late.ObservedAt = time.Now()
	proxyOK(t, store.RecordReceipt(ctx, late))
	check(2, 1)
	items, err := store.OpenTaskCases(ctx)
	proxyOK(t, err)
	if len(items) != 1 || !items[0].Confirmed {
		t.Fatalf("fresh observation not confirmed %+v", items)
	}
}

func TestTaskCaseReviewAfterDeadline(t *testing.T) {
	ctx := t.Context()
	calls, otherCalls := new(admissionCalls), new(admissionCalls)
	task, other := admissionTask(t, calls, "OK"), admissionTask(t, otherCalls, "OK")
	other.Registration.ID = "independent"
	settings := config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, config.PreviewSettings{HTTPTasks: []config.HTTPTask{task, other}})}
	h, db := replayService(t, settings)
	plan := freezeAdmissionTask(t, h)
	var run struct {
		ID string `json:"run_id"`
	}
	submit := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
	replayCall(t, h, "runs", plan.Generation+":first", submit, 202, &run)
	awaitReplay(t, h, run.ID)
	h.(*serviceWithShutdown).Shutdown()
	store := persistence.Runs{DB: db}
	late := releasedTaskFact(t, db, run.ID)
	late.Snapshot = &contract.OperationSnapshot{RemoteStatus: "running"}
	late.ResultID = "uncertain"
	late.ObservedAt = time.Now()
	proxyOK(t, store.RecordReceipt(ctx, late))
	// Age the incident in this isolated database. Restart and redelivery
	// must not grant another automatic window.
	_, err := db.ExecContext(ctx, "UPDATE run_recovery_cases SET opened_at=opened_at-interval '1 minute' WHERE run_id=$1", run.ID)
	proxyOK(t, err)
	_, err = db.ExecContext(ctx, `UPDATE run_events e SET payload=jsonb_set(e.payload,'{deadline}',to_jsonb(k.opened_at+interval '10 seconds'))
 FROM run_recovery_cases k WHERE k.run_id=$1 AND e.run_id=k.run_id AND e.kind='task_recovery_opened'`, run.ID)
	proxyOK(t, err)
	before := calls.total.Load()
	restored, reopened, err := configureService(ctx, settings, false)
	proxyOK(t, err)
	defer reopened.Close()
	defer restored.(*serviceWithShutdown).Shutdown()
	proxyOK(t, store.RecordReceipt(ctx, late))
	var view persistence.RunSnapshot
	replayCall(t, restored, "runs/"+run.ID, "", nil, 200, &view)
	if view.Status != "completed" || !view.OpenCase || view.Released == nil {
		t.Fatalf("history lost after restart %+v", view)
	}
	replayCall(t, restored, "runs", plan.Generation+":blocked", submit, 503, nil)
	if calls.total.Load() != before {
		t.Fatal("automatic control renewed after expiry")
	}
	separate := freezeAdmissionTarget(t, restored, "independent")
	var independent struct {
		ID string `json:"run_id"`
	}
	replayCall(t, restored, "runs", plan.Generation+":independent", map[string]string{"plan_id": separate.ID, "plan_digest": separate.Digest}, 202, &independent)
	awaitReplay(t, restored, independent.ID)
	if otherCalls.starts.Load() != 1 || calls.total.Load() != before {
		t.Fatal("unrelated target touched the isolated operation")
	}
	replayCall(t, restored, "runs", plan.Generation+":still-blocked", submit, 503, nil)
	result := reviewTaskWithKey(t, restored, reopened, run.ID, "test:manual")
	if result.State != "confirmed" || calls.total.Load() != before+1 || calls.starts.Load() != 1 {
		t.Fatalf("review=%+v extra calls=%d", result, calls.total.Load()-before)
	}
	replayCall(t, restored, "runs", plan.Generation+":next", submit, 202, &run)
	awaitReplay(t, restored, run.ID)
}

func TestTaskCaseStopRestart(t *testing.T) {
	ctx := t.Context()
	calls := new(admissionCalls)
	stops := make(chan string, 4)
	calls.onStop = func(id string) { stops <- id }
	settings := admissionTaskSettings(t, calls)
	h, db := replayService(t, settings)
	plan := freezeAdmissionTask(t, h)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", plan.Generation+":original", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	awaitReplay(t, h, run.ID)
	h.(*serviceWithShutdown).Shutdown()
	store := persistence.Runs{DB: db}
	late := releasedTaskFact(t, db, run.ID)
	late.Snapshot = &contract.OperationSnapshot{RemoteStatus: "running"}
	late.ResultID = "uncertain"
	late.ObservedAt = time.Now()
	proxyOK(t, store.RecordReceipt(ctx, late))
	list := func() []persistence.TaskCase {
		items, err := store.OpenTaskCases(ctx)
		proxyOK(t, err)
		return items
	}
	initial := list()
	if len(initial) != 1 || initial[0].Confirmed || initial[0].StopRecorded {
		t.Fatalf("initial isolation %+v", initial)
	}
	calls.hold.Store(true)
	// The stop is acknowledged, but the remote task is still running.
	// First pass reads, stops and reads again. A restart may only read.
	for _, want := range []int32{3, 1, 1} {
		before := calls.total.Load()
		restored, reopened, err := configureService(ctx, settings, false)
		proxyOK(t, err)
		func() {
			defer reopened.Close()
			defer restored.(*serviceWithShutdown).Shutdown()
			for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				if calls.total.Load()-before >= want && (calls.hold.Load() || len(list()) == 0) {
					break
				}
			}
		}()
		if n := calls.total.Load() - before; n != want || len(stops) != 1 || calls.starts.Load() != 1 {
			t.Fatalf("got %d calls want %d, stops=%d starts=%d", n, want, len(stops), calls.starts.Load())
		}
		items := list()
		if !calls.hold.Load() {
			if len(items) != 0 {
				t.Fatalf("release not confirmed %+v", items)
			}
			break
		}
		if len(items) != 1 || !items[0].StopRecorded || !items[0].Confirmed || items[0].ID != initial[0].ID || !items[0].Deadline.Equal(initial[0].Deadline) {
			t.Fatalf("lost stop or renewed budget %+v", items)
		}
		if want == 1 {
			calls.hold.Store(false)
		}
	}
	if id := <-stops; id != late.Call.Handle {
		t.Fatalf("stopped wrong task %s", id)
	}
}
