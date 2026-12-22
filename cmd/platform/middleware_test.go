package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestMiddlewareLedger(t *testing.T) {
	for _, mode := range []string{"automatic", "automatic_wrong_machine", "automatic_changed_hash", "automatic_timeout", "automatic_blocked", "automatic_disconnect", "startup", "startup_disconnect", "startup_drift", "startup_preflight", "normal", "other_project", "missing_dependency", "wrong_target", "disconnect", "cancelled", "changed_roles", "changed_target", "replaced_machine", "changed_dependency", "changed_budget", "blocked", "expired", "same_key", "stale_decision"} {
		t.Run(mode, func(t *testing.T) { checkMiddlewareLedger(t, mode) })
	}
}

func checkMiddlewareLedger(t *testing.T, mode string) {
	automatic := strings.HasPrefix(mode, "automatic")
	if (automatic || strings.HasPrefix(mode, "startup")) && goruntime.GOOS != "linux" {
		t.Skip("requires Linux execution assembly")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const pre = "0123456789abcdef0123456789abcdef"
	const deploy = "11111111111111111111111111111111"
	const instances = `[{"type":"redis","version":"8.0.5","mode":"standalone","distribution":"apt","instance_id":"cache","role_bindings":{"service":["vm"]}}]`
	const prepared = `{"id":"` + pre + `","kind":"middleware_preflight","scope":{"instance_ids":["cache"]},"status":"queued"}`
	const deployment = `{"id":"` + deploy + `","kind":"middleware_deployment","scope":{"instance_ids":["cache"]},"preflight_id":"` + pre + `","status":"%s"}`
	var posts, gets, previews atomic.Int32
	deadline := time.Now().UTC().Add(time.Minute)
	planBody := func(decision string, epoch int64) string {
		group := `{"request":{"type":"redis","version":"8.0.5","mode":"standalone","distribution":"apt","instance_id":"cache","role_bindings":{"service":["vm"]}},"deployment_machine_hashes":{"vm":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"frozen_plan":{"units":[{"unit_id":"u","target_id":"vm"}]},"effective_inputs":{"readiness_checks":[{"name":"config","required":true}]}}`
		if mode == "automatic_wrong_machine" {
			group = strings.ReplaceAll(group, "vm", "replaced")
		}
		return fmt.Sprintf(`{"format":"middleware_batch","instances":{"cache":%s},"decision":"%s","execution_order":["cache"],"expires_epoch":%d}`, group, decision, epoch)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && (r.Header.Get("Origin") != "http://"+r.Host || r.Header.Get("Content-Type") != "application/json") {
			t.Error("Infra would reject the middleware request headers")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.Method + " " + r.RequestURI {
		case "POST /infra/api/middleware/preflights":
			previews.Add(1)
			w.WriteHeader(202)
			fmt.Fprint(w, prepared)
		case "GET /infra/api/deployments/" + pre + "?type=middleware":
			decision := "executable"
			if mode == "blocked" || mode == "automatic_blocked" {
				decision = "blocked"
			}
			epoch := deadline.Unix()
			if mode == "expired" {
				epoch = 1
			}
			fmt.Fprintf(w, `{"id":"%s","kind":"middleware_preflight","scope":{"instance_ids":["cache"]},"status":"succeeded","plan":%s}`, pre, planBody(decision, epoch))
		case "POST /infra/api/deployments":
			posts.Add(1)
			if mode == "disconnect" || mode == "startup_disconnect" || mode == "automatic_disconnect" {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(202)
			fmt.Fprintf(w, deployment, "queued")
		case "GET /infra/api/deployments/" + deploy + "?type=middleware":
			status := "running"
			if gets.Add(1) > 1 {
				status = "succeeded"
			}
			plan := planBody("executable", deadline.Unix())
			if mode == "automatic_changed_hash" {
				plan = strings.Replace(plan, strings.Repeat("a", 64), strings.Repeat("b", 64), 1)
			}
			fmt.Fprintf(w, strings.TrimSuffix(deployment, "}")+`,"plan":%s,"result":{"instances":{"cache":{"units":[{"unit_id":"u","target_id":"vm","status":"succeeded","checks":[{"name":"config","required":true,"status":"succeeded","evidence":["config-ok"]}]}]}}}}`, status, plan)
		default:
			t.Errorf("unexpected request %s", r.RequestURI)
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	settings := replaySettings(t, "http://127.0.0.1:18001/frozen", strings.Repeat("a", 64))
	_, db := replayService(t, settings)
	runs := persistence.Runs{DB: db}
	store, err := artifact.OpenLocalStore(settings.ArtifactRoot)
	must(err)
	defer store.Close()
	index := persistence.ArtifactIndex{DB: db, Now: time.Now}
	pub, err := artifact.NewPublisher(store, index)
	must(err)
	lifecycle, err := artifact.NewLifecycle(pub, index)
	must(err)
	pool, err := executor.NewStartPool(1)
	must(err)
	route := bootstrap.MiddlewareRoute{PreflightMS: 15000, DeploymentMS: 15000, ProjectID: "infra", Service: contract.Ref{ID: "controller", Version: "v1"}, Origin: srv.URL, Target: contract.Ref{ID: "vm", Version: "v1"}, PreflightStep: "pre", DeploymentStep: "deploy", Instances: []byte(instances)}
	if mode == "automatic_timeout" {
		route.DeploymentMS = 850
	}
	scenarios := persistence.Scenarios{DB: db}
	def := scenario.Definition{Ref: contract.Ref{ID: "s", Version: "v1"}, Name: "Infra", ProjectID: "infra", Steps: []scenario.Step{
		{ID: "pre", Capability: contract.Ref{ID: "infra.middleware.preflight", Version: "v1"}, Target: "vm"},
		{ID: "deploy", Capability: contract.Ref{ID: "infra.middleware.deploy", Version: "v1"}, Target: "vm", Dependencies: []scenario.Dependency{{Step: "pre", Gate: scenario.AfterSuccess}}},
	}}
	switch mode {
	case "other_project":
		def.ProjectID = "other"
	case "missing_dependency":
		def.Steps[1].Dependencies = nil
	case "wrong_target":
		def.Steps[1].Target = "other"
	}
	_, err = scenarios.Append(ctx, def, "", "test")
	must(err)
	freezer := planner.Freezer{Store: persistence.Plans{DB: db}, CurrentGeneration: func(context.Context) (string, error) { return settings.Generation, nil }}
	directory, err := bootstrap.LoadCatalog()
	must(err)
	settingsPreview := config.PreviewSettings{Middleware: []config.MiddlewareRoute{config.MiddlewareRoute(route)}}
	preview, err := bootstrap.RecordingPreview(directory, scenarios, freezer, settingsPreview, nil)
	must(err)
	plan, err := preview.Preview(ctx, planner.PreviewRequest{Scenario: def.Ref}, 60000, nil)
	if mode == "other_project" || mode == "missing_dependency" || mode == "wrong_target" {
		if err == nil || plan.ID != "" || posts.Load() != 0 {
			t.Fatal("invalid middleware plan frozen", plan, err)
		}
		return
	}
	must(err)
	if automatic {
		settingsPreview.MiddlewareExecution = true
		settings.PreviewBindingsPath = replayConfig(t, settingsPreview)
		handler, second, err := configureService(ctx, settings, false)
		must(err)
		defer second.Close()
		stopService := sync.OnceFunc(handler.(*serviceWithShutdown).Shutdown)
		defer stopService()
		var run struct {
			ID string `json:"run_id"`
		}
		req := persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}
		replayCall(t, handler, "runs", "test:middleware", req, 202, &run)
		var state string
		for until := time.Now().Add(7 * time.Second); time.Now().Before(until); {
			must(second.QueryRowContext(ctx, "SELECT status FROM runs WHERE run_id=$1 AND slot_released_at IS NULL", run.ID).Scan(&state))
			if state == "needs_review" {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		var retry struct {
			ID string `json:"run_id"`
		}
		replayCall(t, handler, "runs", "test:middleware", req, 202, &retry)
		var wantPosts, wantGets int32 = 1, 2
		if mode == "automatic_blocked" || mode == "automatic_wrong_machine" {
			wantPosts = 0
		}
		if mode != "automatic" && mode != "automatic_changed_hash" {
			wantGets = 0
		}
		if mode == "automatic_timeout" {
			wantGets = 1
		}
		if wantGets == 2 {
			var evidence string
			must(second.QueryRowContext(ctx, `SELECT payload#>>'{fact,snapshot,MiddlewareEvidence}' FROM run_events WHERE run_id=$1 AND step_key='deploy' AND kind='execution_receipt_recorded' ORDER BY seq DESC LIMIT 1`, run.ID).Scan(&evidence))
			want := "checks_passed"
			if mode == "automatic_changed_hash" {
				want = "binding_changed"
			}
			if evidence != want {
				t.Fatalf("unexpected evidence %s", evidence)
			}
		}
		if retry.ID != run.ID || state != "needs_review" || previews.Load() != 1 || posts.Load() != wantPosts || gets.Load() != wantGets {
			var events string
			must(second.QueryRowContext(ctx, "SELECT coalesce(string_agg(kind,',' order by seq),'') FROM run_events WHERE run_id=$1", run.ID).Scan(&events))
			t.Fatalf("automatic %s pre=%d post=%d get=%d events=%s", state, previews.Load(), posts.Load(), gets.Load(), events)
		}
		if mode == "automatic_timeout" {
			stopService()
			settingsPreview.MiddlewareExecution = false
			settings.PreviewBindingsPath = replayConfig(t, settingsPreview)
			recovered, third, err := configureService(ctx, settings, false)
			must(err)
			defer third.Close()
			defer recovered.(*serviceWithShutdown).Shutdown()
			var confirmed bool
			must(third.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_events e JOIN runs r USING(run_id)
 WHERE e.run_id=$1 AND r.status='needs_review' AND r.slot_released_at IS NULL AND e.kind='execution_receipt_recorded'
 AND e.payload#>>'{fact,call,handle}'=$2 AND e.payload#>>'{fact,snapshot,RemoteStatus}'='succeeded')`, run.ID, deploy).Scan(&confirmed))
			if !confirmed || gets.Load() != 2 || posts.Load() != 1 || previews.Load() != 1 {
				t.Fatalf("timeout recovery confirmed=%v queries=%d writes=%d", confirmed, gets.Load(), posts.Load())
			}
		}
		return
	}
	if mode == "changed_dependency" || mode == "changed_budget" {
		original, err := freezer.Store.Find(ctx, plan.ID)
		must(err)
		if mode == "changed_budget" {
			original.Execution.Steps[1].BudgetMS++
		} else {
			original.Execution.Steps[1].Dependencies = nil
		}
		plan.PlanRef, err = freezer.Preview(ctx, func(context.Context) (contract.Ref, planner.Execution, error) {
			return def.Ref, original.Execution, nil
		})
		must(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO runs(run_id,plan_id,status,accepted_at,run_deadline_at,started_at,artifact_retention_ms) VALUES('r',$1,'running',now(),now()+interval '1 minute',now(),60000)`, plan.ID)
	must(err)
	_, err = db.ExecContext(ctx, `INSERT INTO step_runs(run_id,step_key,ordinal,status) VALUES('r','pre',1,'running'),('r','deploy',2,'running')`)
	must(err)
	if mode == "replaced_machine" {
		route.Target.Version = "v2"
	}
	restored, err := freezer.Store.Find(ctx, plan.ID)
	must(err)
	if err := bootstrap.ValidateTrafficPlan(ctx, directory, settingsPreview, nil, restored); !errors.Is(err, runtime.ErrUnsupportedPlan) {
		t.Fatalf("preview-only plan admitted: %v", err)
	}
	frozen := restored.Execution.Steps[0].Binding
	binding, err := json.Marshal(frozen)
	must(err)
	key := dispatch.Binding{Provider: frozen.ProviderImplementation, Executor: frozen.ExecutorImplementation, Digest: frozen.ContractDigest}
	register := func() (*dispatch.Dispatcher, error) {
		return bootstrap.MiddlewareDispatcher([]config.MiddlewareRoute{config.MiddlewareRoute(route)}, runs, pool, map[dispatch.Binding]dispatch.ProviderBinding{}, bootstrap.StartGuard(directory, runs.ValidateStartDispatch), true)
	}
	router, err := register()
	must(err)
	dispatch := runtime.RecordedDispatch{Ledger: runs, Router: router}
	gate, err := runtime.NewStartGate("r", deadline, nil)
	must(err)
	defer gate.Close()
	var original runtime.ConfirmedIntent
	var expiry time.Time
	prepare := func(step, payload string) contract.StartCall {
		op := contract.OperationIntent{RunID: "r", AttemptID: step, StepKey: step, AttemptNo: 1, OperationID: step, ExternalKey: step, Action: contract.ActionStart, Provider: key.Provider, Executor: key.Executor, BindingDigest: key.Digest, Binding: binding, Payload: []byte(payload), RecordedAt: time.Now().UTC(), Deadline: deadline}
		if mode == "changed_target" {
			changed := route
			changed.Target.Version = "v2"
			other, err := changed.ExecutionBinding()
			must(err)
			op.Binding, err = json.Marshal(other)
			must(err)
		}
		h, err := runtime.PrepareIntent(ctx, lifecycle, runs, op, nil)
		must(err)
		must(h.Persist(ctx))
		confirmed, err := h.Confirm(ctx)
		must(err)
		if step == "pre" {
			original = confirmed
		}
		c, err := gate.Authorize(confirmed, "start-"+step, expiry)
		must(err)
		return c
	}
	attempt := func(step string) contract.RecoveryAttempt {
		t.Helper()
		all, err := runs.RecoveryAttempts(ctx, "r")
		must(err)
		for _, a := range all {
			if a.StepKey == step {
				return a
			}
		}
		t.Fatal("missing original attempt")
		return contract.RecoveryAttempt{}
	}
	inspect := func(step string) *contract.OperationSnapshot {
		t.Helper()
		result, err := dispatch.InspectMiddleware(ctx, attempt(step))
		must(err)
		return result
	}
	payload := `{"request_key":"pre","instances":` + instances + `}`
	if mode == "changed_roles" {
		payload = strings.Replace(payload, "vm", "other", 1)
	}
	a, err := dispatch.Start(ctx, prepare("pre", payload))
	if mode == "changed_roles" || mode == "changed_target" || mode == "replaced_machine" || mode == "changed_dependency" || mode == "changed_budget" {
		if err == nil || previews.Load() != 0 {
			t.Fatal("changed machine sent")
		}
		return
	}
	must(err)
	if !a.Stored || a.Fact.StartHandle != pre {
		t.Fatal(a)
	}
	s := inspect("pre")
	if s.Preflight == nil {
		t.Fatal("missing assessment")
	}
	restart := func() {
		t.Helper()
		if mode == "startup_drift" {
			settingsPreview.Middleware[0].Target.Version = "v2"
		}
		settings.PreviewBindingsPath = replayConfig(t, settingsPreview)
		handler, second, err := configureService(ctx, settings, false)
		must(err)
		defer second.Close()
		if service, ok := handler.(*serviceWithShutdown); ok {
			defer service.Shutdown()
		}
		var state string
		must(second.QueryRowContext(ctx, "SELECT status FROM runs WHERE run_id='r' AND slot_released_at IS NULL").Scan(&state))

		var wantGets int32
		if mode == "startup" {
			wantGets = 1
		}
		var wantPosts int32 = 1
		if mode == "startup_preflight" {
			wantPosts = 0
		}
		if state != "needs_review" || gets.Load() != wantGets || posts.Load() != wantPosts || previews.Load() != 1 {
			t.Fatalf("startup: %s gets=%d posts=%d", state, gets.Load(), posts.Load())
		}
		if mode != "startup" {
			return
		}
		var seq int64
		must(second.QueryRowContext(ctx, "SELECT max(seq) FROM run_events WHERE run_id='r' AND step_key='deploy' AND kind='execution_receipt_recorded'").Scan(&seq))
		var review persistence.ReviewResult
		replayCall(t, handler, "runs/r/reconcile", "review-middleware", persistence.ReviewRequest{Operation: "deploy", Seq: seq}, 202, &review)
		id := review.ID
		for until := time.Now().Add(5 * time.Second); review.State == "pending" && time.Now().Before(until); {
			time.Sleep(25 * time.Millisecond)
			replayCall(t, handler, "runs/r/reconciliations/"+id, "", nil, 200, &review)
		}
		if review.ID != id || review.State != "needs_review" || review.Gap != "original_release_unconfirmed" || gets.Load() != 2 || posts.Load() != 1 {
			t.Fatalf("manual review: %+v gets=%d posts=%d", review, gets.Load(), posts.Load())
		}
		must(second.QueryRowContext(ctx, "SELECT status FROM runs WHERE run_id='r' AND slot_released_at IS NULL AND finished_at IS NULL").Scan(&state))
		if state != "needs_review" {
			t.Fatal(state)
		}
	}
	if mode == "startup_preflight" {
		restart()
		return
	}
	keyForDeploy := "deploy"
	if mode == "same_key" {
		keyForDeploy = "pre"
	}
	observed := attempt("pre")
	body, until, err := original.MiddlewareConfirmation(observed, s, keyForDeploy)
	if mode == "blocked" || mode == "expired" || mode == "same_key" {
		if !errors.Is(err, runtime.ErrMiddlewareUnconfirmed) || len(body) != 0 || posts.Load() != 0 {
			t.Fatal("invalid preflight accepted")
		}
		return
	}
	must(err)
	expiry = until
	c := prepare("deploy", string(body))
	if mode == "stale_decision" {
		_, err = db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{fact,snapshot,Preflight,decision}','"blocked"'::jsonb) WHERE run_id='r' AND step_key='pre' AND kind='execution_receipt_recorded' AND payload#>>'{fact,call,action}'='inspect'`)
		must(err)
	}
	if mode == "cancelled" {
		_, err = db.ExecContext(ctx, "UPDATE runs SET stop_requested=true WHERE run_id='r'")
		must(err)
	}
	out, err := dispatch.Start(ctx, c)
	if mode == "cancelled" || mode == "stale_decision" {
		if err == nil || posts.Load() != 0 || !out.Stored {
			t.Fatal(out, err)
		}
		return
	}
	if posts.Load() != 1 || !out.Stored {
		t.Fatal("missing deployment", err)
	}
	retry := c.ExecutionCall()
	retry.RequestID = "new-request"
	if !errors.Is(runs.RecordCall(ctx, retry), persistence.ErrCallAlreadyRecorded) {
		t.Fatal("duplicate launch allowed")
	}
	if mode == "startup_disconnect" {
		restart()
		return
	}
	if mode == "disconnect" {
		_, errRead := dispatch.InspectMiddleware(ctx, attempt("deploy"))
		if !errors.Is(errRead, runtime.ErrMiddlewareUnconfirmed) || gets.Load() != 0 || posts.Load() != 1 {
			t.Fatal("queried or replayed unknown deployment")
		}
		if err == nil || out.Fact.Delivery != contract.DispatchUnknown || out.Fact.StartHandle != "" {
			t.Fatal(out, err)
		}
		return
	}
	must(err)
	if out.Fact.StartHandle != deploy {
		t.Fatal("deployment handle missing")
	}
	if mode == "startup" || mode == "startup_drift" {
		restart()
		return
	}
	router, err = register()
	must(err)
	dispatch.Router = router
	_, err = db.ExecContext(ctx, "UPDATE runs SET stop_requested=true WHERE run_id='r'")
	must(err)
	foreign := attempt("deploy")
	foreign.Handle = pre
	if _, err := dispatch.InspectMiddleware(ctx, foreign); err == nil || gets.Load() != 0 {
		t.Fatal("queried preflight as deployment")
	}
	pending := inspect("deploy")
	done := inspect("deploy")
	if pending.Exited || pending.Reclaimed || pending.RemoteStatus != "running" || !done.Exited || done.Reclaimed || !done.CleanupPending || gets.Load() != 2 || posts.Load() != 1 {
		t.Fatal(pending, done)
	}
}
