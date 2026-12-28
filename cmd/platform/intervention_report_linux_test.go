package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func checkInterventionReport(t *testing.T, ctx context.Context, db *sql.DB, run, mode string) {
	t.Helper()
	repo := persistence.Evaluations{DB: db}
	mux := http.NewServeMux()
	proxyOK(t, transport.RegisterRunReports(mux, repo, "test"))
	read := func(version string) evaluation.Result {
		t.Helper()
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-tick.C:
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v3/runs/"+run+"/report?version="+version, nil))
			if w.Code == http.StatusNotFound && bytes.Contains(w.Body.Bytes(), []byte("report_version_not_found")) {
				continue
			}
			if w.Code != 200 || bytes.Contains(w.Body.Bytes(), []byte("private-route")) || bytes.Contains(w.Body.Bytes(), []byte("127.0.0.1")) {
				t.Fatalf("unexpected report response %d", w.Code)
			}
			var report struct {
				Version string
				Result  evaluation.Result
			}
			proxyOK(t, json.Unmarshal(w.Body.Bytes(), &report))
			if report.Version != version {
				t.Fatalf("requested %s, got %s", version, report.Version)
			}
			return report.Result
		}
	}
	result := read("v1")
	p := result.Intervention
	if p == nil || p.LoadStep != "load" || p.FaultStep != "delay" || p.LoadStopConfirmedAt.IsZero() {
		t.Fatalf("missing original operation or load stop %+v", p)
	}
	states := make(map[string]string)
	for _, d := range result.Dimensions {
		states[d.Name] = d.Status
	}
	if states["effect"] != "unverified" || states["business"] != "unverified" || states["recovery"] != "unverified" || states["environment_reset"] != "not_applicable" {
		t.Fatalf("unexpected business or reset claims %+v", states)
	}
	var raw []byte
	proxyOK(t, db.QueryRowContext(ctx, `SELECT payload->'load_window_check' FROM run_events WHERE run_id=$1 AND kind='run_finished'`, run).Scan(&raw))
	var check evaluation.WindowCheck
	proxyOK(t, json.Unmarshal(raw, &check))
	if p.Windows == nil || !reflect.DeepEqual(*p.Windows, check) {
		t.Fatal("terminal window proof differs from frozen report")
	}
	if mode == "paired_missing_window" {
		if check.Status != "unverified" || states["recovery_load"] != "unverified" || p.RuleLoadOverlapMS != nil || !p.RecoveryStart.IsZero() || !p.StableStart.IsZero() || p.RemovalConfirmedAt.IsZero() {
			t.Fatalf("missing original observation did not invalidate coverage: %+v", p)
		}
		return
	}
	if mode == "paired_before" {
		if p.RuleLoadOverlapMS != nil || !p.RuleAcceptedAt.IsZero() || !p.RemovalConfirmedAt.IsZero() {
			t.Fatalf("invented intervention %+v", p)
		}
	} else if p.RemovalConfirmedAt.IsZero() || p.RuleAcceptedAt.IsZero() || p.RuleMatchedAt.IsZero() || p.RuleLoadOverlapMS == nil {
		t.Fatalf("missing rule interval %+v", p)
	}
	if mode != "paired_normal" {
		if states["recovery_load"] != "unverified" || !p.RecoveryStart.IsZero() || !p.RecoveryEnd.IsZero() {
			t.Fatalf("unverified recovery presented as covered: %+v", p)
		}
		return
	}
	if check.Status != "verified" || check.Count < 1 || states["recovery_load"] != "passed" || *p.RuleLoadOverlapMS < 3000 || p.RecoveryStart.Before(p.RemovalConfirmedAt) || p.RecoveryEnd.After(p.LoadStopConfirmedAt) {
		t.Fatalf("invalid post-cleanup coverage %+v", p)
	}
	for _, phase := range []string{"before", "recovery"} {
		if _, _, _, ok := p.RateSpan(phase); !ok {
			t.Fatalf("lost %s response counts: %+v", phase, check.Rates)
		}
	}
	t.Logf("proxy load overlap %dms, recovery window %v, business %s", *p.RuleLoadOverlapMS, p.RecoveryEnd.Sub(p.RecoveryStart), states["recovery"])
	_, err := repo.Reassess(ctx, run, "test:report", evaluation.Reassessment{Rule: evaluation.LoadRule})
	proxyOK(t, err)
	if !reflect.DeepEqual(read("v2").Intervention, p) || !reflect.DeepEqual(read("v1"), result) {
		t.Fatal("reassessment changed original coverage")
	}
}

// Simulate loss of the last sealed sample after the step succeeded, but before
// the terminal transaction. Keep event numbering and step timestamps intact.
type missingLoadWindow struct{ persistence.Runs }

func (s *missingLoadWindow) CompleteTrafficRun(ctx context.Context, run string, replay bool, finished time.Time) error {
	var seq int64
	err := s.DB.QueryRowContext(ctx, `UPDATE run_events AS sample SET payload=sample.payload-'starts'
 FROM run_events AS delay
 WHERE sample.run_id=$1 AND sample.step_key='load' AND sample.kind='load_observation'
 AND delay.run_id=sample.run_id AND delay.step_key='delay' AND delay.kind='step_finished'
 AND (sample.payload->>'window_end')::timestamptz=(delay.payload#>>'{result,latency,window_end}')::timestamptz RETURNING sample.seq`, run).Scan(&seq)
	if err == sql.ErrNoRows {
		var status, code, end string
		var windows int
		if reason := s.DB.QueryRowContext(ctx, `SELECT status, COALESCE(error_code,''),
 (SELECT count(*) FROM run_events WHERE run_id=$1 AND step_key='load' AND kind='load_observation'),
 COALESCE((SELECT payload#>>'{result,latency,window_end}' FROM run_events
 WHERE run_id=$1 AND step_key='delay' AND kind='step_finished' ORDER BY seq DESC LIMIT 1),'')
 FROM step_runs WHERE run_id=$1 AND step_key='delay'`, run).Scan(&status, &code, &windows, &end); reason != nil {
			return fmt.Errorf("read missing-window fixture prerequisites: %w", reason)
		}
		return fmt.Errorf("no recovery window to corrupt: delay=%s code=%s observations=%d end=%q: %w", status, code, windows, end, err)
	}
	if err != nil {
		return err
	}
	return s.Runs.CompleteTrafficRun(ctx, run, replay, finished)
}
