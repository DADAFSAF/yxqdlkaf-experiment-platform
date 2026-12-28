package main

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

func TestK6ResetRelease(t *testing.T) {
	for _, mode := range []string{"ok", "wrong_volume", "wrong_class", "changed_identity", "changed_baseline", "service_down", "expired", "lost_use", "changed_receipt", "rollback", "recovery"} {
		t.Run(mode, func(t *testing.T) { testK6(t, "reset_handoff_release_"+mode) })
	}
}

func verifyRelease(t *testing.T, ctx context.Context, db *sql.DB, rt *runtime.TrafficRuntime, e *resetEndpoint, run string, proceed chan struct{}, failed chan error, checks *atomic.Int32) {
	t.Helper()
	if e.release == "rollback" {
		_, err := db.ExecContext(ctx, `ALTER TABLE run_events ADD CONSTRAINT reject_finish CHECK(kind<>'run_finished') NOT VALID`)
		proxyOK(t, err)
		defer db.ExecContext(ctx, "ALTER TABLE run_events DROP CONSTRAINT reject_finish")
	}
	// Simulate interruption just before the transition to manual review.
	if e.release == "recovery" {
		_, err := db.ExecContext(ctx, `ALTER TABLE runs ADD CONSTRAINT reject_review CHECK(status<>'needs_review') NOT VALID`)
		proxyOK(t, err)
		defer db.ExecContext(ctx, "ALTER TABLE runs DROP CONSTRAINT reject_review")
	}
	var saved persistence.ResetReadiness
	verified := 0
	rt.Resets.VerifyReadiness = func(ctx context.Context, target persistence.ResetTarget) (persistence.ResetReadiness, error) {
		verified++
		if deadline, ok := ctx.Deadline(); !ok || deadline.After(target.CheckDeadline) || !time.Now().Before(deadline) {
			t.Error("readiness must use the remaining check budget")
		}
		if target.RunID != run || target.PriorProof.ID != "fixture-clearance" || target.Machine.ID != "fixture" ||
			target.ResetHandle != fixtureResetHandle || target.MountHandle != fixtureMountHandle || target.ResetQuery == target.MountQuery ||
			target.Observation.RootUUID != "root" || target.Baseline.ResourceID != "baseline" || target.Lease.ResourceID != "lease" {
			t.Error("wrong site verification target")
		}
		now := time.Now().UTC()
		proof := persistence.ResetReadiness{Target: target, CheckedAt: now, ValidUntil: now.Add(time.Minute),
			Proof: contract.Ref{ID: "fixture-ready", Version: "v1"}, ContinuousBinding: true, ServicesReady: true}
		switch e.release {
		case "recovery":
			if verified == 1 {
				return proof, context.Canceled
			}
		case "changed_receipt":
			_, err := db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{fact,snapshot,Mount,root_uuid}','"other"') WHERE run_id=$1 AND internal_request_id=$2 AND kind='execution_receipt_recorded'`, run, target.MountQuery)
			if err != nil {
				t.Error(err)
			}
		case "changed_identity":
			proof.Target.BindingSHA256 = "replaced"
		case "changed_baseline":
			proof.Target.Baseline.Revision = "r2"
		case "expired":
			proof.ValidUntil = now.Add(-time.Second)
		case "service_down":
			proof.ServicesReady = false
		case "lost_use":
			if _, err := db.ExecContext(ctx, `UPDATE artifact_uses SET released_at=now(),release_reason='{}'::jsonb WHERE attempt_id=$1`, target.ResetAttempt); err != nil {
				t.Error(err)
			}
		}
		saved = proof
		return proof, nil
	}
	close(proceed)
	done := make(chan struct{})
	go func() { rt.Shutdown(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var workerErr error
	select {
	case workerErr = <-failed:
	default:
	}
	ok := e.release == "ok"
	if ok && workerErr != nil || !ok && !errors.Is(workerErr, persistence.ErrResetPending) {
		t.Fatalf("worker: %v", workerErr)
	}
	want := 1
	if e.release == "wrong_volume" || e.release == "wrong_class" {
		want = 0
	}
	if e.release == "changed_receipt" && !errors.Is(workerErr, persistence.ErrReceiptConflict) {
		t.Fatalf("changed receipt should fail digest verification: %v", workerErr)
	}
	if verified != want {
		t.Fatalf("verifier calls=%d expected=%d error=%v", verified, want, workerErr)
	}
	if e.release == "rollback" {
		var pg *pgconn.PgError
		if !errors.As(workerErr, &pg) || pg.ConstraintName != "reject_finish" {
			t.Fatalf("not the final event failure: %v", workerErr)
		}
	}
	runs := persistence.Runs{DB: db}
	if e.release == "recovery" || e.release == "rollback" {
		pending, err := runs.RecoverySnapshot(ctx)
		proxyOK(t, err)
		if len(pending) != 1 {
			t.Fatal("lost recovery record")
		}
		recovery := runtime.TrafficRecovery{Policies: rt.Policies, Plans: rt.Plans, Store: runs, Resets: rt.Resets}
		err = recovery.Sweep(ctx, pending)
		if e.release == "rollback" {
			if !errors.Is(err, persistence.ErrResetPending) || verified != 1 {
				t.Fatalf("automatic release during manual review: %v", err)
			}
		} else {
			proxyOK(t, err)
			if verified != 2 {
				t.Fatal("recovery did not request fresh proof")
			}
			ok = true
		}
	}
	if ok {
		proxyOK(t, runs.CompleteResetRun(ctx, saved))
		changed := saved
		changed.Proof.Version = "other"
		if err := runs.CompleteResetRun(ctx, changed); !errors.Is(err, persistence.ErrReceiptConflict) {
			t.Fatalf("wrong confirmation: %v", err)
		}
	}
	var released bool
	var events, reclaimed, uses, evaluations, finished int
	proxyOK(t, db.QueryRowContext(ctx, `SELECT status='completed' AND slot_released_at IS NOT NULL AND finished_at IS NOT NULL,
 (SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='machine_ready' AND payload#>>'{proof,id}'='fixture-ready' AND seq<r.outcome_event_seq),
 (SELECT count(*) FROM attempts WHERE run_id=$1 AND operation_type IN ('reset','check_mount') AND status='reclaimed'),
 (SELECT count(*) FROM artifact_uses WHERE run_id=$1 AND released_at IS NULL),
 (SELECT count(*) FROM evaluations WHERE run_id=$1 AND initial),
 (SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='run_finished')
 FROM runs r WHERE run_id=$1`, run).Scan(&released, &events, &reclaimed, &uses, &evaluations, &finished))
	expected, held := 0, 1
	if ok {
		expected, held = 1, 0
	}
	if e.release == "lost_use" {
		held = 0
	}
	if released != ok || events != expected || reclaimed != 2*expected || uses != held || evaluations != expected || finished != expected {
		t.Fatalf("released=%v ready=%d reclaimed=%d holds=%d initial=%d finished=%d worker=%v", released, events, reclaimed, uses, evaluations, finished, workerErr)
	}
	pending, err := (&runtime.AdmissionGate{}).Refresh(ctx, runs)
	proxyOK(t, err)
	if len(pending) != 1-expected {
		t.Fatalf("pending=%d", len(pending))
	}
	e.verify(t, db, run, checks.Load())
	e.verifyResult(t, db, run, false)
	if ok {
		_, err := db.ExecContext(ctx, `UPDATE attempts SET operation_type='unrecognized_reset'
 WHERE run_id=$1 AND operation_type='reset'`, run)
		proxyOK(t, err)
		broken, err := runs.RecoverySnapshot(ctx)
		proxyOK(t, err)
		if len(broken) != 1 || !broken[0].TerminalIncomplete {
			t.Fatal("released reset plan without its reset attempt")
		}
		_, err = db.ExecContext(ctx, `UPDATE attempts SET operation_type='reset'
 WHERE run_id=$1 AND operation_type='unrecognized_reset'`, run)
		proxyOK(t, err)
		verifyMachineHistory(t, ctx, db, runs, run)
		var original string
		err = db.QueryRowContext(ctx, `SELECT payload->>'mount_query' FROM run_events WHERE run_id=$1 AND kind='machine_ready'`, run).Scan(&original)
		proxyOK(t, err)
		_, err = db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{mount_query}',payload->'reset_query')
 WHERE run_id=$1 AND kind='machine_ready'`, run)
		proxyOK(t, err)
		broken, err = runs.RecoverySnapshot(ctx)
		proxyOK(t, err)
		if len(broken) != 1 || !broken[0].TerminalIncomplete {
			t.Fatal("accepted reset query as mount confirmation")
		}
		_, err = db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{mount_query}',to_jsonb($2::text))
 WHERE run_id=$1 AND kind='machine_ready'`, run, original)
		proxyOK(t, err)
		// A released hold pointing at a different proof must not open intake.
		_, err = db.ExecContext(ctx, `UPDATE artifact_uses SET release_reason=jsonb_set(release_reason,'{proof_digest}',to_jsonb(repeat('a',64)))
 WHERE run_id=$1 AND input_slot='summary'`, run)
		proxyOK(t, err)
		pending, err := runs.RecoverySnapshot(ctx)
		proxyOK(t, err)
		if len(pending) != 1 || !pending[0].TerminalIncomplete {
			t.Fatal("accepted mismatched release proof")
		}
		_, err = db.ExecContext(ctx, `UPDATE artifact_uses SET release_reason=jsonb_set(release_reason,'{proof_digest}',
 (SELECT payload->'proof_digest' FROM run_events WHERE run_id=$1 AND kind='machine_ready')) WHERE run_id=$1 AND input_slot='summary'`, run)
		proxyOK(t, err)
		pending, err = runs.RecoverySnapshot(ctx)
		proxyOK(t, err)
		if len(pending) != 0 {
			t.Fatal("failed to restore original evidence")
		}
		_, err = db.ExecContext(ctx, `DELETE FROM run_events WHERE run_id=$1 AND kind='machine_ready'`, run)
		proxyOK(t, err)
		pending, err = runs.RecoverySnapshot(ctx)
		proxyOK(t, err)
		if len(pending) != 1 || !pending[0].TerminalIncomplete {
			t.Fatal("lost readiness proof not isolated")
		}
	}
}

func verifyMachineHistory(t *testing.T, ctx context.Context, db *sql.DB, runs persistence.Runs, run string) {
	t.Helper()
	for _, tc := range []struct{ operation, action, path, value string }{
		{"reset", "start", "{fact,start_handle}", `"foreign"`},
		{"check_mount", "start", "{fact,start_handle}", `"foreign"`},
		{"check_mount", "inspect", "{fact,snapshot,Mount,root_uuid}", `"wrong-volume"`},
		{"check_mount", "inspect", "{fact,snapshot,Mount,root_lvm}", "false"},
		{"check_mount", "inspect", "{fact,snapshot,Mount,status}", `"unknown"`},
		{"check_mount", "inspect", "{fact,snapshot,Mount,health}", `"unhealthy"`},
	} {
		var seq int64
		var original []byte
		err := db.QueryRowContext(ctx, `SELECT e.seq,e.payload FROM run_events e JOIN attempts a USING(run_id,step_key,attempt_id)
 WHERE e.run_id=$1 AND a.operation_type=$2 AND e.kind='execution_receipt_recorded'
 AND e.payload#>>'{fact,call,action}'=$3 AND e.payload#>$4::text[] IS NOT NULL`, run, tc.operation, tc.action, tc.path).Scan(&seq, &original)
		proxyOK(t, err)
		_, err = db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,$3::text[],$4::jsonb) WHERE run_id=$1 AND seq=$2`, run, seq, tc.path, tc.value)
		proxyOK(t, err)
		pending, err := runs.RecoverySnapshot(ctx)
		proxyOK(t, err)
		if len(pending) != 1 || !pending[0].TerminalIncomplete {
			t.Errorf("released after changing %s %s %s", tc.operation, tc.action, tc.path)
		}
		_, err = db.ExecContext(ctx, `UPDATE run_events SET payload=$3::jsonb WHERE run_id=$1 AND seq=$2`, run, seq, string(original))
		proxyOK(t, err)
	}
}
