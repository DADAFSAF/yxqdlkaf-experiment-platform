package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

type hiddenReadyAck struct {
	persistence.Runs
	writes    *atomic.Int32
	committed chan struct{}
	release   chan struct{}
}

func (s hiddenReadyAck) RecordStepReady(ctx context.Context, f contract.ReceiptFact) error {
	zone := time.FixedZone("test", 8*3600)
	f.Call.Deadline = f.Call.Deadline.In(zone)
	f.ObservedAt = f.ObservedAt.In(zone)
	if err := s.Runs.RecordStepReady(ctx, f); err != nil {
		return err
	}
	if s.writes.Add(1) == 1 {
		close(s.committed)
		return persistence.ErrExecutionWriteUnknown
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.release:
		return nil
	}
}

// Hold the child after the handle is durable, before its worker can
// observe a terminal result. Restart only after the parent has exited.
type interruptedChild struct {
	hiddenReadyAck
	started, parentDone chan struct{}
	shutdown            <-chan struct{}
}

func (s interruptedChild) MarkTrafficStepStarted(ctx context.Context, i contract.OperationIntent) error {
	if err := s.Runs.MarkTrafficStepStarted(ctx, i); err != nil {
		return err
	}
	if i.StepKey == "child" {
		close(s.started)
		select {
		case <-s.shutdown:
			return context.Canceled
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
func (s interruptedChild) CompleteTrafficStep(ctx context.Context, c persistence.TrafficCompletion) error {
	if err := s.Runs.CompleteTrafficStep(ctx, c); err != nil {
		return err
	}
	if c.StepKey == "parent" {
		close(s.parentDone)
	}
	return nil
}

func TestHTTPTaskReadyGate(t *testing.T) {
	for _, mode := range []string{"ready", "lost_ready", "missing", "live", "gap", "restart", "restart_once", "exit_then_running", "exit_then_live", "running_released", "live_released", "running_bad_flag", "live_bad_flag"} {
		badRelease := mode == "running_released" || mode == "running_bad_flag"
		stale := mode == "exit_then_running" || mode == "exit_then_live" || badRelease
		loseObservation := mode == "gap" || mode == "live_released" || mode == "live_bad_flag"
		observe, live := mode != "missing" && !stale, mode == "live" || loseObservation
		restart := mode == "restart" || mode == "restart_once"
		t.Run(mode, func(t *testing.T) {
			var starts, reads, stops atomic.Int32
			var cleanup, pending, gap atomic.Bool
			var ids sync.Map
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodPost && r.URL.Path == "/jobs" {
					id := r.Header.Get("Idempotency-Key")
					if id == "" {
						t.Error("no key")
						w.WriteHeader(400)
						return
					}
					number := starts.Add(1)
					ids.Store(id, number)
					if mode == "lost_ready" && number == 1 {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					w.WriteHeader(http.StatusAccepted)
					json.NewEncoder(w).Encode(map[string]string{"job": id})
					return
				}
				id := strings.TrimPrefix(r.URL.Path, "/jobs/")
				number, ok := ids.Load(id)
				if !ok {
					t.Error("unknown task")
					http.NotFound(w, r)
					return
				}
				if live && number == int32(2) && r.Method == http.MethodDelete {
					stops.Add(1)
					w.WriteHeader(http.StatusNoContent)
					return
				}
				if r.Method != http.MethodGet {
					t.Error("unexpected control")
					http.NotFound(w, r)
					return
				}
				phase, released := "OK", true
				if stale && number == int32(1) {
					switch reads.Add(1) {
					case 1:
						if mode == "running_bad_flag" {
							json.NewEncoder(w).Encode(map[string]any{"job": id, "phase": "BUSY", "released": "true"})
							return
						}
						if badRelease {
							phase = "BUSY" // contradicts the release flag
						} else {
							released = false // exited but not yet reclaimed
						}
					case 2:
						if !badRelease {
							phase, released = "BUSY", false
						}
					}
				}
				if loseObservation && number == int32(1) && starts.Load() == 2 && !gap.Swap(true) {
					if mode == "live_bad_flag" {
						json.NewEncoder(w).Encode(map[string]any{"job": id, "phase": "BUSY", "released": 1})
						return
					}
					if mode == "live_released" {
						json.NewEncoder(w).Encode(map[string]any{"job": id, "phase": "BUSY", "released": true})
						return
					}
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if number == int32(1) && observe && reads.Add(1) < 8 && (starts.Load() == 1 || loseObservation && stops.Load() == 0) {
					phase, released = "BUSY", false
				}
				if live && number == int32(2) {
					phase, released = "BUSY", false
					if stops.Load() > 0 {
						phase, released = "STOP", cleanup.Load()
						if !released {
							pending.Store(true)
						}
					}
				}
				json.NewEncoder(w).Encode(map[string]any{"job": id, "phase": phase, "released": released})
			}))
			t.Cleanup(server.Close)
			task := config.HTTPTask{Registration: config.Registration{Authority: "test", ID: "fixture", Revision: "1"}, ProjectID: "shop", Origin: server.URL, Readiness: contract.TaskRunningV1,
				Start: "/jobs", Inspect: "/jobs/{handle}", Stop: "/jobs/{handle}", StopMethod: "DELETE", RequestKey: "request", TimeoutKey: "ttl", Handle: "job", Status: "phase", Released: "released",
				States: map[string]string{"OK": "succeeded", "BUSY": "running", "STOP": "cancelled", "FAIL": "failed"}}
			gateName := "when_ready"
			if live || mode == "restart" || mode == "exit_then_live" {
				task.Readiness = contract.TaskLiveV1
				gateName = "while_running"
			}
			settings := config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, config.PreviewSettings{HTTPTasks: []config.HTTPTask{task}})}
			_, db, err := configureService(t.Context(), settings, true)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			runs := persistence.Runs{DB: db}
			gate := &runtime.AdmissionGate{}
			if _, err := gate.Refresh(t.Context(), runs); err != nil {
				t.Fatal(err)
			}
			service, _, stop, err := assembleRecording(t.Context(), runs, gate, settings, &startupRecovery{})
			if err != nil {
				t.Fatal(err)
			}
			stop = sync.OnceFunc(stop)
			defer stop()
			mux := http.NewServeMux()
			if err := transport.RegisterScenarios(mux, persistence.Scenarios{DB: db}, false); err != nil {
				t.Fatal(err)
			}
			if err := installPreview(mux, db, settings); err != nil {
				t.Fatal(err)
			}
			transport.RegisterRunSubmission(mux, service, false)
			step := func(key string) map[string]any {
				return map[string]any{"id": key, "target": "fixture", "capability": contract.Ref{ID: "task.http.execute", Version: "v1"}, "parameters": map[string]int{"timeoutSeconds": 10}}
			}

			store := hiddenReadyAck{runs, new(atomic.Int32), make(chan struct{}), make(chan struct{})}
			if stale {
				close(store.release)
			}
			service.(*runtime.TrafficRuntime).Store = store
			interrupted := interruptedChild{store, make(chan struct{}), make(chan struct{}), service.(*runtime.TrafficRuntime).Parent.Done()}
			if restart {
				service.(*runtime.TrafficRuntime).Store = interrupted
			}
			child := step("child")
			child["dependencies"] = []map[string]string{{"step": "parent", "gate": gateName}}
			steps := []any{step("parent"), child}
			if mode == "missing" {
				success, terminal := step("success"), step("terminal")
				success["dependencies"] = []map[string]string{{"step": "child", "gate": "after_success"}}
				terminal["dependencies"] = []map[string]string{{"step": "child", "gate": "after_terminal"}}
				steps = append(steps, success, terminal)
			}
			var scene struct{ Configuration struct{ Ref contract.Ref } }
			replayCall(t, mux, "scenarios", "", map[string]any{"project_id": "shop", "name": "ready", "steps": steps}, 201, &scene)
			var plan planner.PlanRef
			replayCall(t, mux, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
			var run struct {
				ID string `json:"run_id"`
			}
			replayCall(t, mux, "runs", "test:ready", persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}, 202, &run)
			if observe {
				select {
				case <-store.committed:
				case <-time.After(4 * time.Second):
					t.Fatalf("no readiness, starts=%d inspections=%d", starts.Load(), reads.Load())
				}
				page, err := runs.Timeline(t.Context(), run.ID, 0, 100)
				close(store.release)
				if err != nil || page.Snapshot.Steps[0].Ready == nil || page.Snapshot.Steps[1].Schedulable != nil {
					t.Fatalf("unexpected timing: %+v %v", page.Snapshot.Steps, err)
				}
				if parent := page.Snapshot.Steps[0]; parent.Effective == nil || parent.Effective.After(*parent.Ready) {
					t.Fatal("readiness predates the confirmed start")
				}
			}
			if restart {
				for _, phase := range []chan struct{}{interrupted.started, interrupted.parentDone} {
					select {
					case <-phase:
					case <-time.After(4 * time.Second):
						t.Fatal("interruption barrier not reached")
					}
				}
				stop()
				fresh := &runtime.AdmissionGate{}
				unresolved, err := fresh.Refresh(t.Context(), runs)
				if err != nil || len(unresolved) != 1 {
					t.Fatalf("expected one isolated run: %v, %d", err, len(unresolved))
				}
				_, _, shutdown, err := assembleRecording(t.Context(), runs, fresh, settings, &startupRecovery{pending: unresolved})
				if err != nil {
					t.Fatal(err)
				}
				defer shutdown()
			}
			for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				page, err := runs.Timeline(t.Context(), run.ID, 0, 100)
				if err != nil {
					t.Fatal(err)
				}
				if live && pending.Load() && !cleanup.Load() {
					if page.Snapshot.Released != nil {
						t.Fatal("released before remote cleanup")
					}
					cleanup.Store(true)
				}
				if page.Snapshot.Released == nil {
					continue
				}
				child := page.Snapshot.Steps[1]
				if restart {
					var retained bool
					err := db.QueryRowContext(t.Context(), `SELECT count(*)=1 AND bool_and(
 payload#>>'{result,remote_task,status}'='succeeded'
 AND payload#>>'{result,remote_task,task_id}'=(SELECT operation_id FROM attempts WHERE run_id=$1 AND step_key='child'))
 FROM run_events WHERE run_id=$1 AND step_key='child' AND kind='step_finished'`, run.ID).Scan(&retained)
					if err != nil || !retained {
						t.Fatalf("original remote result missing: %v", err)
					}
					wantRun, wantChild, wantCode := "failed", "failed", "dependency_unconfirmed"
					if mode == "restart_once" {
						wantRun, wantChild, wantCode = "completed", "succeeded", ""
					}
					if starts.Load() != 2 || stops.Load() != 0 || page.Snapshot.Steps[0].Status != "succeeded" || child.Status != wantChild || child.ErrorCode != wantCode || page.Snapshot.Status != wantRun {
						t.Fatalf("recovered status=%s parent=%s child=%s reason=%s starts=%d stops=%d", page.Snapshot.Status, page.Snapshot.Steps[0].Status, child.Status, child.ErrorCode, starts.Load(), stops.Load())
					}
					return
				}
				if live {
					if loseObservation && (!gap.Load() || reads.Load() >= 8) {
						t.Fatal("stop did not follow the first observation gap")
					}
					if starts.Load() != 2 || stops.Load() != 1 || child.ErrorCode != "dependency_lost" || page.Snapshot.Status != "failed" {
						t.Fatalf("lost dependency: %+v starts=%d stops=%d", page.Snapshot, starts.Load(), stops.Load())
					}
					return
				}
				if stale {
					wantReads := int32(3) // exit, stale running, release
					if badRelease {
						wantReads = 2 // contradictory response, release
					}
					if reads.Load() != wantReads || page.Snapshot.Steps[0].Status != "succeeded" ||
						child.Status != "skipped" || page.Snapshot.Status != "failed" {
						t.Fatalf("release not verified: reads=%d run=%s parent=%s child=%s", reads.Load(), page.Snapshot.Status, page.Snapshot.Steps[0].Status, child.Status)
					}
					if starts.Load() != 1 || stops.Load() != 0 || store.writes.Load() != 0 ||
						page.Snapshot.Steps[0].Ready != nil || child.Schedulable != nil || child.ErrorCode != "prerequisite_unavailable" {
						t.Fatalf("invalid readiness: starts=%d ready=%d child=%s error=%s", starts.Load(), store.writes.Load(), child.Status, child.ErrorCode)
					}
					return
				}
				if !observe {
					var traced bool
					if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM run_events c JOIN run_events p ON p.run_id=c.run_id
 AND p.seq=(c.payload#>>'{blocked_by,event_seq}')::bigint
 WHERE c.run_id=$1 AND c.step_key='child' AND c.kind='step_finished'
 AND c.payload#>>'{blocked_by,condition}'='when_ready' AND c.payload#>>'{blocked_by,status}'='succeeded'
 AND p.kind='step_finished' AND p.step_key='parent' AND p.seq<c.seq)`, run.ID).Scan(&traced); err != nil || !traced {
						t.Fatalf("missing blocker %v", err)
					}
					if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM run_events c
 JOIN run_events s ON s.run_id=c.run_id AND s.step_key='success' AND s.kind='step_finished'
 AND (s.payload#>>'{blocked_by,event_seq}')::bigint=c.seq
 AND s.payload#>>'{blocked_by,status}'='skipped'
 JOIN run_events t ON t.run_id=c.run_id AND t.step_key='terminal' AND t.kind='step_schedulable'
 AND (t.payload#>>'{prerequisites,0,event_seq}')::bigint=c.seq
 AND t.payload#>>'{prerequisites,0,condition}'='after_terminal'
 WHERE c.run_id=$1 AND c.step_key='child' AND c.kind='step_finished')`, run.ID).Scan(&traced); err != nil || !traced {
						t.Fatalf("missing downstream evidence %v", err)
					}
					if page.Snapshot.Steps[2].Status != "skipped" || page.Snapshot.Steps[3].Status != "succeeded" {
						t.Fatalf("wrong branch outcomes: %+v", page.Snapshot.Steps)
					}
					if page.Snapshot.Status != "failed" || page.Snapshot.OutcomeReason != "prerequisite_unavailable" || starts.Load() != 2 || store.writes.Load() != 0 || child.ErrorCode != "prerequisite_unavailable" || child.Schedulable != nil {
						t.Fatalf("false readiness: %+v", page.Snapshot)
					}
					return
				}
				var ok bool
				err = db.QueryRow(`SELECT count(*)=1 AND bool_and(e.seq>proof.seq AND e.seq<child.seq AND child.seq<finish.seq)
 FROM run_events e JOIN run_events proof ON proof.run_id=e.run_id AND proof.seq=(e.payload->>'receipt_seq')::bigint
 JOIN run_events window_event ON window_event.run_id=e.run_id AND window_event.kind='step_schedulable' AND window_event.step_key='child'
 AND window_event.payload#>>'{prerequisites,0,condition}'='when_ready'
 AND window_event.payload#>>'{prerequisites,0,status}'='ready'
 AND (window_event.payload#>>'{prerequisites,0,event_seq}')::bigint=e.seq
 AND window_event.payload#>>'{prerequisites,0,attempt_id}'=e.attempt_id
 JOIN run_events child ON child.run_id=e.run_id AND child.step_key='child' AND child.kind='start_intent_recorded'
 JOIN run_events finish ON finish.run_id=e.run_id AND finish.step_key='parent' AND finish.kind='step_finished'
 WHERE e.run_id=$1 AND e.kind='step_ready' AND proof.kind='execution_receipt_recorded' AND proof.payload#>>'{fact,snapshot,RemoteStatus}'='running'`, run.ID).Scan(&ok)
				if err != nil || !ok || starts.Load() != 2 || store.writes.Load() != 2 || page.Snapshot.Status != "completed" {
					t.Fatalf("evidence ordering: %v %+v", err, page.Snapshot)
				}
				return
			}
			t.Fatal("run never released")
		})
	}
}

// A readiness event can qualify a third step while both workers are busy.
func TestReadyWhileWorkersBusy(t *testing.T) {
	var calls admissionCalls
	calls.hold.Store(true)
	settings := admissionTaskSettings(t, &calls)
	cfg, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.HTTPTasks[0].Readiness = contract.TaskRunningV1
	settings.PreviewBindingsPath = replayConfig(t, cfg)
	h, db := replayService(t, settings)
	defer calls.hold.Store(false)
	step := func(key string, seconds int) map[string]any {
		return map[string]any{"id": key, "target": "fixture", "capability": contract.Ref{ID: "task.http.execute", Version: "v1"}, "parameters": map[string]int{"timeoutSeconds": seconds}}
	}
	child := step("child", 1)
	child["dependencies"] = []map[string]string{{"step": "left", "gate": "when_ready"}, {"step": "right", "gate": "when_ready"}}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": "busy", "steps": []any{step("left", 15), step("right", 15), child}}, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	var run struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", "test:busy", persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}, 202, &run)
	var expired bool
	for until := time.Now().Add(6 * time.Second); time.Now().Before(until); time.Sleep(25 * time.Millisecond) {
		err := db.QueryRowContext(t.Context(), `SELECT COALESCE(step_deadline_at <= statement_timestamp(),false)
 FROM step_runs WHERE run_id=$1 AND step_key='child'`, run.ID).Scan(&expired)
		if err != nil {
			t.Fatal(err)
		}
		if expired {
			break
		}
	}
	calls.hold.Store(false)
	report := awaitReplay(t, h, run.ID)
	var skipped bool
	err = db.QueryRowContext(t.Context(), `SELECT status='skipped' AND error_code='deadline_exceeded'
      AND (SELECT count(*) FROM run_events WHERE run_id=$1 AND step_key='child' AND kind='step_schedulable')=1
      AND (SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='step_ready' AND step_key IN ('left','right'))=2
      AND NOT EXISTS (SELECT 1 FROM attempts WHERE run_id=$1 AND step_key='child')
      FROM step_runs WHERE run_id=$1 AND step_key='child'`, run.ID).Scan(&skipped)
	if err != nil || !skipped {
		t.Errorf("queued step should expire without a new window or attempt: %v", err)
	}
	if !expired || calls.starts.Load() != 2 || report.RunStatus != "failed" || report.Reason != "deadline_exceeded" {
		t.Fatalf("expired while queued=%t starts=%d status=%s reason=%s", expired, calls.starts.Load(), report.RunStatus, report.Reason)
	}
}
