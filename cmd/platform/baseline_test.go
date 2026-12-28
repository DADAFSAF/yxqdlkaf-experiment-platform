package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestReportBaseline(t *testing.T) {
	h, db := replayService(t, replaySettings(t, "http://127.0.0.1:18001/frozen", strings.Repeat("a", 64)))
	_, err := db.ExecContext(t.Context(), `
 INSERT INTO scenario_versions(scenario_id,version,project_id,definition,digest,created_by,created_at) VALUES('s','v1','shop','{}',repeat('a',64),'test',now());
 INSERT INTO plans VALUES ('p','s','v1','shop','{}',repeat('a',64),'g',now());
 INSERT INTO runs(run_id,plan_id,status,accepted_at,run_deadline_at,started_at,finished_at,slot_released_at,artifact_retention_ms)
 VALUES('r','p','completed','2025-12-31T23:59:59Z','2026-01-01T00:01:00Z','2026-01-01T00:00:00Z','2026-01-01T00:00:05Z','2026-01-01T00:00:05Z',60000);
 INSERT INTO evaluations(evaluation_id,run_id,rule_version,state,initial,fixed_inputs,created_at) VALUES('ev','r','rule','completed',true,'{}',now());
 INSERT INTO reports VALUES('rep','v1','r','ev','{"run_status":"completed","dimensions":[{"name":"execution","status":"passed"}],"evidence":[{"status":"verified"}],"replay":{"matched":3,"mismatched":1,"unknown":0,"not_sent":0}}',now());`)
	if err != nil {
		t.Fatal(err)
	}
	ref := persistence.BaselineRef{Run: "r", Report: "rep", Evaluation: "ev", Version: "v1", Rule: "rule", Metric: "replay_match_v1"}
	var b, c persistence.Baseline
	replayCall(t, h, "baselines", "", ref, 200, &b)
	replayCall(t, h, "baselines", "", ref, 200, &c)
	if b != c || b.Numerator != 3 || b.Denominator != 4 || b.ID == "" {
		t.Fatalf("wrong baseline %+v", b)
	}
	c = persistence.Baseline{}
	replayCall(t, h, "baselines/"+b.ID, "", nil, 200, &c)
	if b != c {
		t.Fatal("lookup differs")
	}
	replayCall(t, h, "runs/r/measurement?version=v1&report_id=rep&evaluation_id=ev&rule_version=rule&metric=replay_match_v1", "", nil, 200, nil)
	_, err = db.ExecContext(t.Context(), `
INSERT INTO evaluations(evaluation_id,run_id,rule_version,state,initial,fixed_inputs,created_at) VALUES('ev2','r','rule','completed',false,'{}',now());
INSERT INTO reports VALUES('rep','v2','r','ev2','{"run_status":"completed","dimensions":[],"load_intervention":{
"stable_start":"2026-01-01T00:00:01Z","stable_end":"2026-01-01T00:00:04Z","rule_accepted_at":"2026-01-01T00:00:02Z","rule_matched_at":"2026-01-01T00:00:02.5Z",
"removal_confirmed_at":"2026-01-01T00:00:03Z","load_stop_confirmed_at":"2026-01-01T00:00:04Z",
"recovery_start":"2026-01-01T00:00:03Z","recovery_end":"2026-01-01T00:00:04Z","required_recovery_ms":1000,
"window_check":{"status":"verified","count":6,"first_seq":1,"last_seq":9,
"rates":{"width_ms":500,"fault_start_seq":3,"before":{"first_seq":1,"last_seq":2,"count":2,"failed":1,"responses":100},"recovery":{"first_seq":8,"last_seq":9,"count":2,"failed":4,"responses":200}}}}}',now());`)
	if err != nil {
		t.Fatal(err)
	}
	load := persistence.BaselineRef{Run: "r", Report: "rep", Evaluation: "ev2", Version: "v2", Rule: "rule", Metric: "load_error_rate_v1", Window: "before"}
	var left, right persistence.Baseline
	replayCall(t, h, "baselines", "", load, 200, &left)
	replayCall(t, h, "baselines/"+left.ID, "", nil, 200, nil)
	path := "runs/r/measurement?version=v2&report_id=rep&evaluation_id=ev2&rule_version=rule&metric=load_error_rate_v1"
	replayCall(t, h, path+"&window=recovery", "", nil, 200, &right)
	if left.ID == right.ID || left.Phase != "before" || right.Phase != "recovery" || left.Numerator != 1 || right.Denominator != 200 || !left.End.Before(right.Start) {
		t.Fatalf("mixed spans: %+v %+v", left, right)
	}
	replayCall(t, h, path, "", nil, 409, nil)
	replayCall(t, h, path+"&window=before&window=recovery", "", nil, 400, nil)
	// Publishing a later version cannot move the original comparison window.
	replayCall(t, h, "baselines/"+b.ID, "", nil, 200, nil)
	t.Run("concurrent_save", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		start := make(chan struct{})
		type result struct {
			baseline persistence.Baseline
			err      error
		}
		done := make(chan result, 2)
		// Only the read-only measurement exists for this phase so far.
		for range 2 {
			go func() {
				<-start
				item, err := (persistence.Evaluations{DB: db}).SaveBaseline(ctx, right.BaselineRef)
				done <- result{item, err}
			}()
		}
		close(start)
		for range 2 {
			if r := <-done; r.err != nil || r.baseline != right {
				t.Errorf("concurrent save: %+v", r)
			}
		}
		var count int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM baselines WHERE baseline_id=$1", right.ID).Scan(&count); err != nil || count != 1 {
			t.Fatalf("saved rows=%d, err=%v", count, err)
		}
		expired, stop := context.WithTimeout(ctx, 0)
		defer stop()
		if _, err := (persistence.Evaluations{DB: db}).FindBaseline(expired, right.ID); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expired lookup: %v", err)
		}
		var restored persistence.Baseline
		replayCall(t, h, "baselines/"+right.ID, "", nil, 200, &restored)
		if restored != right {
			t.Fatal("lookup changed after interruption")
		}
	})
	t.Run("invalid_id", func(t *testing.T) {
		replayCall(t, h, "baselines/"+strings.Repeat("g", 64), "", nil, 400, nil)
	})
	t.Run("declared_units", func(t *testing.T) {
		for _, tc := range []struct {
			unit   string
			status int
		}{{"ratio", 200}, {"calls", 503}, {"unknown", 503}, {"percent", 200}} {
			t.Run(tc.unit, func(t *testing.T) {
				_, err := db.ExecContext(t.Context(), `UPDATE baselines SET compare_contract=jsonb_set(compare_contract,'{unit}',to_jsonb($2::text)) WHERE baseline_id=$1`, b.ID, tc.unit)
				if err != nil {
					t.Fatal(err)
				}
				var saved persistence.Baseline
				replayCall(t, h, "baselines/"+b.ID, "", nil, tc.status, &saved)
				expected := b
				expected.Unit = tc.unit
				if tc.status == 200 && saved != expected {
					t.Fatalf("changed counts or scope: %+v", saved)
				}
			})
		}
	})
	t.Run("saved_zero", func(t *testing.T) {
		_, err := db.ExecContext(t.Context(), `INSERT INTO evaluations(evaluation_id,run_id,rule_version,state,initial,fixed_inputs,created_at)
			VALUES('ev3','r','rule','completed',false,'{}',now());
			INSERT INTO reports SELECT 'rep','v3','r','ev3',jsonb_set(body,'{replay,matched}','0'),now() FROM reports WHERE version='v1'`)
		if err != nil {
			t.Fatal(err)
		}
		zero := ref
		zero.Evaluation, zero.Version = "ev3", "v3"
		var saved persistence.Baseline
		replayCall(t, h, "baselines", "", zero, 200, &saved)
		if saved.Numerator != 0 || saved.Denominator != 1 {
			t.Fatal("explicit zero lost", saved)
		}
		for _, tc := range []struct {
			name, patch string
			status      int
		}{
			{"absent", `{}`, 503},
			{"null", `{"numerator":null}`, 503},
			{"restored", `{"numerator":0}`, 200},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := db.ExecContext(t.Context(), "UPDATE baselines SET compare_contract=(compare_contract-'numerator') || $2::jsonb WHERE baseline_id=$1", saved.ID, tc.patch); err != nil {
					t.Fatal(err)
				}
				replayCall(t, h, "baselines/"+saved.ID, "", nil, tc.status, nil)
			})
		}
	})
	ref.Evaluation = "another"
	replayCall(t, h, "baselines", "", ref, 409, nil)
	if _, err = db.ExecContext(t.Context(), "UPDATE baselines SET compare_contract=compare_contract || '{\"numerator\":0}'::jsonb"); err != nil {
		t.Fatal(err)
	}
	replayCall(t, h, "baselines/"+b.ID, "", nil, 503, nil)
}
