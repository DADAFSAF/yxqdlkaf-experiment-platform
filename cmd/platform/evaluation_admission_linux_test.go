package main

import (
	"context"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
)

func TestPendingReportDoesNotHoldSlot(t *testing.T) {
	calls := new(admissionCalls)
	h, db := replayService(t, admissionTaskSettings(t, calls))
	plan := freezeAdmissionTask(t, h)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	// Pause only the worker claim in this test database. Terminal commit,
	// admission and report reads still go through their production paths.
	_, err := db.ExecContext(ctx, `
CREATE TABLE claim_gate (id int);
CREATE FUNCTION wait_for_gate() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM claim_gate;
    RETURN NEW;
END $$;
CREATE TRIGGER pause_claim BEFORE UPDATE ON evaluations
    FOR EACH ROW WHEN (OLD.initial AND OLD.state='pending' AND NEW.state='running')
    EXECUTE FUNCTION wait_for_gate();`)
	proxyOK(t, err)
	gate, err := db.BeginTx(ctx, nil)
	proxyOK(t, err)
	defer gate.Rollback()
	_, err = gate.ExecContext(ctx, "LOCK TABLE claim_gate IN ACCESS EXCLUSIVE MODE")
	proxyOK(t, err)

	submit := func(key string) string {
		t.Helper()
		var run struct {
			ID string `json:"run_id"`
		}
		replayCall(t, h, "runs", plan.Generation+":"+key, map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
		return run.ID
	}
	first := submit("first")
	for {
		var blocked bool
		proxyOK(t, db.QueryRowContext(ctx, `SELECT EXISTS (
            SELECT FROM pg_locks WHERE relation='claim_gate'::regclass AND NOT granted
            AND database=(SELECT oid FROM pg_database WHERE datname=current_database()))`).Scan(&blocked))
		if blocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	path := "runs/" + first
	var pending, rejected struct{ Code string }
	replayCall(t, h, path+"/report", "", nil, 409, &pending)
	replayCall(t, h, path+"/reevaluate", "early", evaluation.Reassessment{Rule: evaluation.HTTPTaskRule}, 409, &rejected)
	if pending.Code != "report_pending" || rejected.Code != "initial_report_pending" {
		t.Fatalf("report=%q reassessment=%q", pending.Code, rejected.Code)
	}
	var clean bool
	proxyOK(t, db.QueryRowContext(ctx, `SELECT slot_released_at IS NOT NULL
        AND (SELECT count(*) FROM evaluations WHERE run_id=$1)=1
        AND NOT EXISTS (SELECT FROM requests WHERE run_id=$1 AND operation='reevaluate')
        FROM runs WHERE run_id=$1`, first).Scan(&clean))
	if !clean {
		t.Fatal("slot not released or early reassessment accepted")
	}
	second := submit("second")
	if first == second {
		t.Fatal("new submission reused the previous run")
	}
	proxyOK(t, gate.Rollback())
	awaitReplay(t, h, first)
	awaitReplay(t, h, second)
	if calls.starts.Load() != 2 {
		t.Fatalf("expected one start per run, got %d", calls.starts.Load())
	}
}
