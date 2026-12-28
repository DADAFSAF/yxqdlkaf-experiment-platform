package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

func proxyOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Both the management server and the data endpoint are disposable loopback
// processes. Never allow this test to address an existing deployment.
func isolatedProxy(t *testing.T, bin string) config.ProxyControl {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	t.Cleanup(upstream.Close)
	return isolatedProxyRoute(t, bin, upstream.URL)
}
func isolatedProxyRoute(t *testing.T, bin, endpoint string) config.ProxyControl {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	proxyOK(t, err)
	addr := ln.Addr().String()
	_, port, err := net.SplitHostPort(addr)
	proxyOK(t, err)
	proxyOK(t, ln.Close())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	cmd := exec.CommandContext(ctx, bin, "-host", "127.0.0.1", "-port", port)
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	proxyOK(t, cmd.Start())
	cfg := config.ProxyControl{BaseURL: "http://" + addr, Upstream: strings.TrimPrefix(endpoint, "http://")}
	client := http.Client{Timeout: time.Second}
	for start := time.Now(); ; {
		resp, e := client.Get(cfg.BaseURL + "/version")
		if e == nil {
			resp.Body.Close()
			break
		}
		if time.Since(start) > 4*time.Second {
			t.Fatal(e)
		}
		time.Sleep(20 * time.Millisecond)
	}
	resp, err := client.Post(cfg.BaseURL+"/proxies", "application/json", strings.NewReader(`{"name":"private-route","listen":"127.0.0.1:0","upstream":"`+cfg.Upstream+`"}`))
	proxyOK(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatal(resp.Status)
	}
	var created struct{ Listen string }
	proxyOK(t, json.NewDecoder(resp.Body).Decode(&created))
	cfg.Listen = created.Listen
	return cfg
}

// Supply closed, synthetic load windows just for this control-channel test.
type proxyWindows struct{}

func (proxyWindows) RecordLoadWindow(context.Context, contract.LoadObservation) error { return nil }

func TestProxyOriginalRule(t *testing.T) {
	bin := os.Getenv("PG_V3_TEST_TOXIPROXY")
	if bin == "" {
		t.Skip("set PG_V3_TEST_TOXIPROXY to the isolated 2.13.0 executable")
	}
	checkProxyRule(t, func(t *testing.T) config.ProxyControl { return isolatedProxy(t, bin) })
}

func checkProxyRule(t *testing.T, routeFor func(*testing.T) config.ProxyControl) {
	t.Helper()
	for _, mode := range []string{"acknowledged", "ambiguous_removal", "ambiguous_creation", "late_and_lost", "restart_after_lost_reply", "prior_order_restart"} {
		t.Run(mode, func(t *testing.T) {
			late := mode != "acknowledged" && mode != "ambiguous_removal"
			route := routeFor(t)
			u, err := url.Parse(route.BaseURL)
			proxyOK(t, err)
			relay := httputil.NewSingleHostReverseProxy(u)
			var creates, deletes atomic.Int32
			var ambiguousRead atomic.Bool
			started, release := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			relay.ModifyResponse = func(r *http.Response) error {
				// Corrupt only the reply, leaving the real proxy effect intact.
				extra := ""
				if mode == "ambiguous_creation" && r.Request.Method == "POST" {
					extra = `"name":"unrelated",`
				}
				if mode == "ambiguous_removal" && r.Request.Method == "GET" && r.Request.URL.Path != "/version" &&
					deletes.Load() == 1 && ambiguousRead.CompareAndSwap(false, true) {
					extra = `"toxics":[{"name":"unexpected"}],`
				}
				if extra != "" {
					body, err := io.ReadAll(r.Body)
					r.Body.Close()
					if err != nil || len(body) == 0 || body[0] != '{' {
						t.Error("missing proxy response", err)
						return errors.New("missing proxy response")
					}
					r.Body = io.NopCloser(strings.NewReader("{" + extra + string(body[1:])))
					r.Header.Del("Content-Length")
					r.ContentLength = -1
				} else if late && r.Request.Method == "POST" {
					r.Body.Close()
					r.Body = io.NopCloser(strings.NewReader("{}"))
					r.Header.Del("Content-Length")
					r.ContentLength = -1
					r.StatusCode = 502
				}
				return nil
			}
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "DELETE" {
					deletes.Add(1)
				}
				if r.Method == "POST" && creates.Add(1) == 1 && late {
					close(started)
					<-release
				}
				relay.ServeHTTP(w, r)
			}))
			defer front.Close()
			defer resume()
			route.BaseURL = front.URL
			settings, preview, params := loadFixture(t, "http://"+route.Listen)
			preview.LatencyTargets[0].Control = &route
			preview.LatencyTargets[0].ToolVersion = "2.13.0"
			settings.PreviewBindingsPath = replayConfig(t, preview)
			h, db := replayService(t, settings)
			plan := checkLatencyPreview(t, h, persistence.Plans{DB: db}, params, preview)
			store := persistence.Runs{DB: db}
			dir, err := bootstrap.LoadCatalog()
			proxyOK(t, err)
			bindings := map[dispatch.Binding]dispatch.ProviderBinding{}
			proxyOK(t, registerLatency(dir, preview.LatencyTargets, bindings, bootstrap.RetainedControls{}))
			var priorKey dispatch.Binding
			if mode == "prior_order_restart" {
				// The old release launched this operation before the response was lost.
				plan = priorOrderPlan(t, persistence.Plans{DB: db}, plan.PlanRef, 1, preview.LatencyTargets[0])
				b := plan.Execution.Steps[1].Binding
				pool, e := executor.NewStartPool(1)
				proxyOK(t, e)
				old, e := provider.NewToxiproxy(preview.LatencyTargets[0], b, pool)
				proxyOK(t, e)
				priorKey = dispatch.Binding{Provider: b.ProviderImplementation, Executor: b.ExecutorImplementation, Digest: b.ContractDigest}
				if _, exists := bindings[priorKey]; exists {
					t.Fatal("old digest registered without pending operation")
				}
				bindings[priorKey] = dispatch.ProviderBinding{Start: old, Control: old}
			}
			router, err := dispatch.New(bindings, store.ValidateStartDispatch, store.ValidateControlDispatch)
			proxyOK(t, err)
			d := runtime.RecordedDispatch{Router: router, Ledger: store}
			local, err := artifact.OpenLocalStore(settings.ArtifactRoot)
			proxyOK(t, err)
			defer local.Close()
			idx := persistence.ArtifactIndex{DB: db}
			pub, err := artifact.NewPublisher(local, idx)
			proxyOK(t, err)
			lifecycle, err := artifact.NewLifecycle(pub, idx)
			proxyOK(t, err)
			ctx := t.Context()
			now := time.Now().UTC().Truncate(time.Microsecond)
			deadline := now.Add(13 * time.Second)
			_, err = store.Accept(ctx, persistence.Admission{RunID: "proxy-run", Source: "api", RequestID: "proxy-req", IdempotencyKey: plan.Generation + ":proxy", PlanGeneration: plan.Generation,
				AcceptedAt: now.Add(-6 * time.Second), ArtifactRetention: time.Hour, Submission: persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}})
			proxyOK(t, err)
			step := plan.Execution.Steps[1]
			proxyOK(t, store.RecordStepWindow(ctx, "proxy-run", step.ID, persistence.StepWindow{Eligible: now, Deadline: deadline}))
			binding, err := json.Marshal(step.Binding)
			proxyOK(t, err)
			op := contract.OperationIntent{RunID: "proxy-run", StepKey: step.ID, AttemptID: "proxy-attempt", OperationID: "proxy-op", AttemptNo: 1, Action: contract.ActionStart,
				Provider: step.Binding.ProviderImplementation, Executor: step.Binding.ExecutorImplementation, Binding: binding, BindingDigest: step.Binding.ContractDigest,
				Payload: step.Intent, RecordedAt: now, Deadline: deadline}
			proxyOK(t, runtime.BindLatencyRule(&op))
			handoff, err := runtime.PrepareIntent(ctx, lifecycle, store, op, nil)
			proxyOK(t, err)
			proxyOK(t, handoff.Persist(ctx))
			confirmed, err := handoff.Confirm(ctx)
			proxyOK(t, err)
			var tick atomic.Int64
			g, err := runtime.NewStartGate(op.RunID, deadline, func() time.Time {
				if n := tick.Load(); n != 0 {
					return time.Unix(0, n).UTC()
				}
				return time.Now()
			})
			proxyOK(t, err)
			defer g.Close()
			load := contract.OperationIntent{RunID: op.RunID, StepKey: "load", AttemptID: "load-attempt", OperationID: "load-op", Action: contract.ActionStart, RecordedAt: now.Add(-5 * time.Second), Deadline: deadline, Payload: plan.Execution.Steps[0].Intent}
			proxyOK(t, g.BindLoad(load, step.ID, make(chan struct{})))
			_, origin, err := capability.DecodeLoadStart(load)
			proxyOK(t, err)
			if _, err := g.Authorize(confirmed, "early", time.Time{}); err == nil {
				t.Fatal("premature authorization")
			}
			for i := 0; i < 5; i++ {
				a := load.RecordedAt.Add(time.Duration(i) * time.Second)
				tick.Store(a.Add(time.Second).UnixNano())
				_, err := g.CommitLoad(ctx, proxyWindows{}, contract.LoadObservation{Origin: origin, Start: a, End: a.Add(time.Second), ReceivedAt: a.Add(time.Second), Starts: 5, Covered: true})
				proxyOK(t, err)
			}
			tick.Store(0)
			call, err := g.Authorize(confirmed, "create", time.Time{})
			proxyOK(t, err)
			var out runtime.DispatchOutcome
			var launchErr error
			done := make(chan struct{})
			go func() { defer close(done); out, launchErr = d.Start(ctx, call) }()
			if late {
				select {
				case <-started:
				case <-done:
					t.Fatalf("no POST: %v", launchErr)
				case <-time.After(4 * time.Second):
					t.Fatal("creation not sent")
				}
				at, e := d.RemoveLatency(ctx, op, deadline)
				if !at.IsZero() || !errors.Is(e, runtime.ErrProxyRemovalPending) || deletes.Load() != 0 {
					t.Fatalf("premature release %v %v", at, e)
				}
				resume()
			}
			<-done
			if !out.Stored || late && (launchErr == nil || out.Fact.Delivery != contract.DispatchUnknown) || !late && (launchErr != nil || out.Fact.StartHandle != op.ExternalKey) {
				t.Fatalf("start %+v err=%v", out, launchErr)
			}
			repeat := call.ExecutionCall()
			repeat.RequestID = "another"
			if !errors.Is(store.RecordCall(ctx, repeat), persistence.ErrCallAlreadyRecorded) {
				t.Fatal("duplicate create allowed")
			}
			client := http.Client{Timeout: time.Second}
			before := time.Now()
			resp, err := client.Get("http://" + route.Listen)
			proxyOK(t, err)
			resp.Body.Close()
			if resp.StatusCode != 204 || time.Since(before) < 90*time.Millisecond {
				t.Fatal("downstream delay not applied")
			}
			if mode == "restart_after_lost_reply" || mode == "prior_order_restart" {
				pending, e := store.RecoverySnapshot(ctx)
				proxyOK(t, e)
				if len(pending) != 1 || len(pending[0].Attempts) != 1 || pending[0].Attempts[0].Handle != "" {
					t.Fatal("expected one unresolved creation without a handle")
				}
				if mode == "prior_order_restart" {
					fresh := map[dispatch.Binding]dispatch.ProviderBinding{}
					proxyOK(t, registerLatency(dir, preview.LatencyTargets, fresh, bootstrap.PendingControls(pending)))
					if access := fresh[priorKey]; access.Control == nil || access.Start != nil || access.OutageStop != nil {
						t.Fatal("expected only the retained control route")
					}
					d.Router, e = dispatch.New(fresh, store.ValidateStartDispatch, store.ValidateControlDispatch)
					proxyOK(t, e)
				}
				recovery := runtime.TrafficRecovery{Store: store, Plans: persistence.Plans{DB: db}, Dispatch: d}
				proxyOK(t, recovery.Sweep(ctx, pending))
				var reason string
				proxyOK(t, db.QueryRowContext(ctx, "SELECT error_code FROM step_runs WHERE run_id=$1 AND step_key=$2", op.RunID, op.StepKey).Scan(&reason))
				if reason != "recovery_load_unverified" || creates.Load() != 1 || deletes.Load() != 1 {
					t.Fatalf("restart lost cleanup boundary: %s", reason)
				}
				return
			}
			if mode == "ambiguous_removal" {
				at, err := d.RemoveLatency(ctx, op, deadline)
				var confirmed bool
				proxyOK(t, db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM run_events WHERE kind='proxy_removal_confirmed' AND run_id='proxy-run')").Scan(&confirmed))
				if !ambiguousRead.Load() || !errors.Is(err, runtime.ErrProxyRemovalPending) || !at.IsZero() || confirmed || deletes.Load() != 1 {
					t.Fatalf("unverified removal: time=%v confirmed=%t deletes=%d err=%v", at, confirmed, deletes.Load(), err)
				}
			}
			lost := &lostRemovalAck{Runs: store}
			if !late {
				d.Ledger = lost
			}
			removed, err := d.RemoveLatency(ctx, op, deadline)
			proxyOK(t, err)
			if !late && (lost.inspect != 1 || lost.confirm != 2) {
				t.Fatalf("expected original inspect and proof retry: %+v", lost)
			}
			if removed.IsZero() || creates.Load() != 1 || deletes.Load() != 1 {
				t.Fatal("expected exactly one creation and deletion")
			}
			// Retry after a lost confirmation. Reinspect but never recreate,
			// delete a second time or append another confirmation.
			again, err := d.RemoveLatency(ctx, op, deadline)
			proxyOK(t, err)
			if again.Before(removed) || creates.Load() != 1 || deletes.Load() != 1 {
				t.Fatal("cleanup retry changed the original effect")
			}
			var count int
			proxyOK(t, db.QueryRowContext(ctx, "SELECT count(*) FROM run_events WHERE kind='proxy_removal_confirmed' AND run_id='proxy-run'").Scan(&count))
			if count != 1 {
				t.Fatal("missing original removal proof")
			}
		})
	}
}

// Simulate two lost commit acknowledgements after the actual inserts.
type lostRemovalAck struct {
	persistence.Runs
	inspect, confirm int
}

func (s *lostRemovalAck) RecordReceipt(ctx context.Context, f contract.ReceiptFact) error {
	if err := s.Runs.RecordReceipt(ctx, f); err != nil {
		return err
	}
	if f.Call.Action == contract.ActionInspect {
		s.inspect++
		if s.inspect == 1 {
			return persistence.ErrExecutionWriteUnknown
		}
	}
	return nil
}
func (s *lostRemovalAck) RecordProxyRemoval(ctx context.Context, c contract.ExecutionCall, decide func([]persistence.ProxyEvent) (string, error)) error {
	if err := s.Runs.RecordProxyRemoval(ctx, c, decide); err != nil {
		return err
	}
	s.confirm++
	if s.confirm == 1 {
		return persistence.ErrExecutionWriteUnknown
	}
	return nil
}
