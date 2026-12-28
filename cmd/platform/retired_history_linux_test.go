package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// Seed immutable history at the storage boundary. All user actions go through
// production routes, including the ordinary step ahead of the retired one.
func TestRetiredHistoryBoundary(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) }))
	defer endpoint.Close()
	task := config.HTTPTask{Registration: config.Registration{Authority: "test", ID: "target", Revision: "1"}, ProjectID: "shop", Origin: endpoint.URL, Start: "/jobs", Inspect: "/jobs/{handle}", Stop: "/jobs/{handle}", StopMethod: "DELETE", RequestKey: "key", TimeoutKey: "ttl", Handle: "id", Status: "phase", Released: "released", States: map[string]string{"OK": "succeeded", "RUN": "running", "FAIL": "failed"}}
	settings := config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, config.PreviewSettings{HTTPTasks: []config.HTTPTask{task}})}
	h, db := replayService(t, settings)
	plain := scenario.Step{ID: "first", Capability: capability.HTTPTaskRef, Target: task.ID}
	draft := scenario.Definition{ProjectID: "shop", Name: "source", Steps: []scenario.Step{plain}}
	var source scenario.Version
	replayCall(t, h, "scenarios", "", draft, 201, &source)
	var ref planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": source.Definition.Ref.ID, "scenario_version": source.Definition.Ref.Version}, 201, &ref)
	plans := persistence.Plans{DB: db}
	snapshot, err := plans.Find(ctx, ref.ID)
	proxyOK(t, err)
	retired := scenario.Step{ID: "retired", Capability: contract.Ref{ID: "infra.middleware.deploy", Version: "v1"}, Target: task.ID, Dependencies: []scenario.Dependency{{Step: "first", Gate: scenario.AfterSuccess}}}
	draft.Ref = contract.Ref{ID: "history", Version: "v1"}
	draft.Steps = append(draft.Steps, retired)
	_, err = (persistence.Scenarios{DB: db}).Append(ctx, draft, "", "history")
	proxyOK(t, err)
	old := snapshot.Execution.Steps[0]
	old.ID = retired.ID
	old.Capability = retired.Capability
	old.Dependencies = retired.Dependencies
	old.Binding.Provider = contract.Ref{ID: contract.MiddlewareProvider, Version: "v1"}
	old.Binding.ProviderImplementation = old.Binding.Provider
	old.Binding.ExecutorImplementation = contract.Ref{ID: "infra-http", Version: "v1"}
	old.AdapterContract = retired.Capability
	snapshot.Execution.Steps = append(snapshot.Execution.Steps, old)
	snapshot.Scenario = draft.Ref
	snapshot.ID = "historical"
	snapshot.Digest, err = planner.ExecutionDigest(snapshot.Execution)
	proxyOK(t, err)
	proxyOK(t, plans.Create(ctx, snapshot))
	var history scenario.Version
	replayCall(t, h, "scenarios/history/versions/v1", "", nil, 200, &history)
	replayCall(t, h, "plans/historical", "", nil, 200, nil)
	if len(history.Definition.Steps) != 2 || history.Definition.Steps[1].Capability != retired.Capability {
		t.Fatal("lost historical identity")
	}
	t.Run("import", func(t *testing.T) {
		replayCall(t, h, "scenarios/import-steps", "", scenario.StepImport{Source: draft.Ref}, 422, nil)
	})
	t.Run("copy", func(t *testing.T) {
		copy := draft
		copy.From = &draft.Ref
		copy.Ref = contract.Ref{}
		replayCall(t, h, "scenarios", "", copy, 422, nil)
	})
	t.Run("only-active", func(t *testing.T) {
		var imported struct{ Steps []scenario.Step }
		replayCall(t, h, "scenarios/import-steps", "", scenario.StepImport{Source: draft.Ref, Include: []string{"first"}}, 200, &imported)
		if len(imported.Steps) != 1 || imported.Steps[0].Capability != plain.Capability {
			t.Fatal("unexpected import")
		}
	})
	t.Run("revision", func(t *testing.T) {
		replayCall(t, h, "scenarios/history/versions", "", map[string]any{"base_version": "v1", "name": "revision", "project_id": "shop", "steps": draft.Steps}, 422, nil)
	})
	t.Run("retired-tool", func(t *testing.T) {
		for _, id := range []string{contract.MiddlewareProvider, capability.HarnessProvider} {
			step := plain
			step.Provider = contract.Ref{ID: id, Version: "v2"}
			replayCall(t, h, "scenarios", "", scenario.Definition{ProjectID: "shop", Name: "retired", Steps: []scenario.Step{step}}, 422, nil)
		}
	})
	t.Run("preview", func(t *testing.T) {
		replayCall(t, h, "plans", "", map[string]string{"scenario_id": "history", "scenario_version": "v1"}, 422, nil)
	})
	submission := persistence.Submission{PlanID: snapshot.ID, PlanDigest: snapshot.Digest}
	replayCall(t, h, "runs", "test:blocked", submission, 422, nil)
	runs := persistence.Runs{DB: db}
	seed := func(id string) {
		_, err := runs.Accept(ctx, persistence.Admission{RunID: id, Source: "api", RequestID: "req-" + id, IdempotencyKey: "test:" + id, PlanGeneration: snapshot.Generation, AcceptedAt: time.Now(), ArtifactRetention: time.Hour, Submission: submission})
		proxyOK(t, err)
	}
	seed("failed")
	for _, step := range snapshot.Execution.Steps {
		proxyOK(t, runs.CompleteTrafficStep(ctx, persistence.TrafficCompletion{RunID: "failed", StepKey: step.ID, FailureCode: "recovery_not_dispatched", FinishedAt: time.Now()}))
	}
	proxyOK(t, runs.CompleteTrafficRun(ctx, "failed", false, time.Now()))
	_, err = runs.RetrySource(ctx, "failed", snapshot.ID)
	proxyOK(t, err)
	replayCall(t, h, "plans", "", map[string]string{"retry_of": "failed", "source_plan_id": snapshot.ID}, 422, nil)
	replayCall(t, h, "runs", "test:retry", map[string]string{"retry_of": "failed", "plan_id": snapshot.ID, "plan_digest": snapshot.Digest}, 422, nil)
	seed("pending")
	// Restore a real pending intent and an old receipt from before retirement.
	// New calls must be refused even when the immutable attempt is present.
	start := time.Now().UTC().Truncate(time.Microsecond)
	end := start.Add(time.Minute)
	proxyOK(t, runs.RecordStepWindow(ctx, "pending", old.ID, persistence.StepWindow{Eligible: start, Deadline: end}))
	binding, err := json.Marshal(old.Binding)
	proxyOK(t, err)
	op := contract.OperationIntent{RunID: "pending", StepKey: old.ID, AttemptID: "archived", OperationID: "previous", AttemptNo: 1, Action: contract.ActionStart, Provider: old.Binding.ProviderImplementation, Executor: old.Binding.ExecutorImplementation, Binding: binding, BindingDigest: old.Binding.ContractDigest, Payload: old.Intent, RecordedAt: start, Deadline: end, ExternalKey: "previous"}
	proxyOK(t, runs.StoreIntent(ctx, op, nil))
	call := (contract.StartCall{RequestID: "archived-call", Intent: op}).ExecutionCall()
	if err := runs.RecordCall(ctx, call); !errors.Is(err, persistence.ErrReceiptConflict) {
		t.Fatalf("retired call admitted: %v", err)
	}
	body, err := json.Marshal(call)
	proxyOK(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload,internal_request_id)
	SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'execution_call_recorded',now(),now(),jsonb_build_object('digest',$4::text,'call',$5::jsonb),$6 FROM run_events WHERE run_id=$1`, op.RunID, op.StepKey, op.AttemptID, fmt.Sprintf("%x", sha256.Sum256(body)), string(body), call.RequestID)
	proxyOK(t, err)
	proxyOK(t, runs.RecordReceipt(ctx, contract.ReceiptFact{Call: call, Delivery: contract.DispatchUnknown, ResultID: "returned", ObservedAt: time.Now().UTC()}))
	h.(*serviceWithShutdown).Shutdown()
	reopened, store, err := configureService(ctx, settings, false)
	proxyOK(t, err)
	defer store.Close()
	defer reopened.(*serviceWithShutdown).Shutdown()
	review := reviewOriginalTask(t, reopened, store, "pending")
	if review.State != "needs_review" || review.Operation != "previous" {
		t.Fatalf("unverified retired operation was resolved: %+v", review)
	}
	var status string
	var held bool
	var count int
	proxyOK(t, store.QueryRow("SELECT status,slot_released_at IS NULL,(SELECT count(*) FROM runs) FROM runs WHERE run_id='pending'").Scan(&status, &held, &count))
	if status != "needs_review" || !held || count != 2 || calls.Load() != 0 {
		t.Fatalf("status=%s held=%v runs=%d calls=%d", status, held, count, calls.Load())
	}
}
