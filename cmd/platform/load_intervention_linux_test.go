package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

func TestK6Intervention(t *testing.T) {
	if os.Getenv("PG_V3_TEST_TOXIPROXY") == "" {
		t.Skip("requires isolated Toxiproxy 2.13.0")
	}
	interventionCases(t, testK6)
}

// Exercise the same k6 and PostgreSQL paths when only the proxy binary is absent.
func TestK6InterventionContract(t *testing.T) {
	interventionCases(t, func(t *testing.T, mode string) { testK6WithProxy(t, mode, pairedProxyFixture) })
}

func interventionCases(t *testing.T, run func(*testing.T, string)) {
	t.Helper()
	for _, mode := range []string{"paired_counter", "paired_counter_wrong", "paired_counter_zero", "paired_normal", "paired_prepared", "paired_prepare_failed", "paired_missing_window", "paired_before", "paired_after", "paired_gap", "paired_cancel", "paired_outage"} {
		t.Run(mode, func(t *testing.T) { run(t, mode) })
	}
}

type interruptedStream struct {
	contract.LoadStream
	injected *atomic.Bool
}

func (s interruptedStream) Windows() <-chan contract.LoadObservation {
	if s.injected.Load() {
		return nil
	}
	return s.LoadStream.Windows()
}

type interruptedCallLedger struct {
	persistence.Runs
	dropped atomic.Bool
}

func (l *interruptedCallLedger) RecordCall(ctx context.Context, call contract.ExecutionCall) error {
	if call.StepKey == "delay" && call.Action == contract.ActionStop && l.dropped.CompareAndSwap(false, true) {
		return driver.ErrBadConn
	}
	return l.Runs.RecordCall(ctx, call)
}

type interventionRouter struct {
	runtime.ExecutionRouter
	injected *atomic.Bool
	gap      bool
}

func (r interventionRouter) Collect(ctx context.Context, c contract.CollectCall) (contract.CollectReceipt, error) {
	return r.ExecutionRouter.(interface {
		Collect(context.Context, contract.CollectCall) (contract.CollectReceipt, error)
	}).Collect(ctx, c)
}
func (r interventionRouter) Start(ctx context.Context, c contract.StartCall) (contract.StartReceipt, error) {
	out, err := r.ExecutionRouter.Start(ctx, c)
	if err == nil && out.Delivery == contract.Dispatched && c.Intent.Provider.ID == capability.ToxiproxyImplementation {
		r.injected.Store(true)
	}
	if r.gap && out.Load != nil {
		out.Load = interruptedStream{out.Load, r.injected}
	}
	return out, err
}

func checkLoadIntervention(t *testing.T, settings config.DatabaseSettings, db *sql.DB, plan planner.PlanRef, mode string, injected *atomic.Bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 22*time.Second)
	defer cancel()
	runs := persistence.Runs{DB: db}
	gate := &runtime.AdmissionGate{}
	_, err := gate.Refresh(ctx, runs)
	proxyOK(t, err)
	service, _, stop, err := assembleRecording(ctx, runs, gate, settings, &startupRecovery{})
	proxyOK(t, err)
	defer stop()
	rt := service.(*runtime.TrafficRuntime)
	if mode == "paired_missing_window" {
		rt.Store = &missingLoadWindow{Runs: runs}
	}
	failure := make(chan error, 1)
	rt.ReportError = func(e error) { failure <- e }
	ledger := &interruptedCallLedger{Runs: runs}
	if mode == "paired_outage" {
		rt.Dispatch.Ledger = ledger
	} else {
		rt.Dispatch.Router = interventionRouter{rt.Dispatch.Router, injected, mode == "paired_gap"}
	}
	run, err := rt.Submit(ctx, "test:pair", persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest})
	proxyOK(t, err)
	poll := time.NewTicker(40 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case err := <-failure:
			t.Fatal(err)
		case <-poll.C:
		}
		if mode == "paired_cancel" && injected.Load() {
			_, err := rt.Cancel(ctx, run.RunID, "stop-pair", persistence.Cancellation{Reason: "fixture stop"})
			proxyOK(t, err)
		}
		var done bool
		proxyOK(t, db.QueryRowContext(ctx, "SELECT slot_released_at IS NOT NULL FROM runs WHERE run_id=$1", run.RunID).Scan(&done))
		if done {
			break
		}
	}
	if mode == "paired_outage" {
		if !ledger.dropped.Load() {
			t.Fatal("did not exercise storage outage")
		}
	} else if injected.Load() == (mode == "paired_before") {
		t.Fatal("unexpected intervention dispatch")
	}
	checkInterventionEvents(t, ctx, db, run.RunID, mode)
}

func checkInterventionEvents(t *testing.T, ctx context.Context, db *sql.DB, id, mode string) {
	t.Helper()
	var status, code string
	var creates, ready, confirmed, recovered int
	var lifetime float64
	err := db.QueryRowContext(ctx, `SELECT s.status,COALESCE(s.error_code,''),
 count(*) FILTER(WHERE e.kind='execution_call_recorded' AND e.step_key='delay' AND e.payload#>>'{call,action}'='start'),
 count(*) FILTER(WHERE e.kind='step_ready' AND e.payload ? 'load_observation_seq'),
 count(*) FILTER(WHERE e.kind='proxy_removal_confirmed'),
 count(*) FILTER(WHERE e.kind='step_finished' AND (e.payload#>>'{result,latency,window_start}')::timestamptz >=
    (e.payload#>>'{result,latency,removed_at}')::timestamptz AND
    (e.payload#>>'{result,latency,window_end}')::timestamptz-(e.payload#>>'{result,latency,window_start}')::timestamptz=interval '500 milliseconds'),
 COALESCE(extract(epoch FROM (max(e.observed_at) FILTER(WHERE e.kind='proxy_removal_confirmed') -
    min(e.observed_at) FILTER(WHERE e.kind='execution_receipt_recorded' AND e.step_key='delay' AND e.payload#>>'{fact,call,action}'='start'))),0)
 FROM step_runs s JOIN run_events e USING(run_id) WHERE s.run_id=$1 AND s.step_key='delay' GROUP BY s.status,s.error_code`, id).Scan(&status, &code, &creates, &ready, &confirmed, &recovered, &lifetime)
	proxyOK(t, err)
	t.Logf("delay=%s code=%s ready=%d starts=%d confirmed=%d recovery=%d lifetime=%.3fs", status, code, ready, creates, confirmed, recovered, lifetime)
	checkInterventionReport(t, ctx, db, id, mode)
	if mode == "paired_before" {
		if status != "skipped" || creates+confirmed+recovered != 0 {
			t.Fatal("unexpected intervention after early exit")
		}
		return
	}
	if mode == "paired_outage" {
		if creates != 1 || confirmed != 1 || recovered != 0 || code != "storage_outage" {
			t.Fatal("storage interruption not reconciled")
		}
		return
	}
	if creates != 1 || ready != 1 || confirmed != 1 {
		t.Fatal("missing original creation or cleanup")
	}
	if mode == "paired_normal" || mode == "paired_missing_window" {
		if status != "succeeded" || recovered != 1 || lifetime < 3 {
			t.Fatal("expected original duration and fresh recovery evidence")
		}
	} else if status != "failed" || code != "dependency_lost" || recovered != 0 || lifetime >= 3 || lifetime <= 0 {
		t.Fatal("interruption did not trigger prompt original-rule cleanup")
	}
}
