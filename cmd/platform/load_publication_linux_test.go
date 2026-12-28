package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

func TestK6SummaryRestart(t *testing.T) { testK6(t, "summary_restart") }

func TestK6UnpublishedRestart(t *testing.T) { testK6(t, "unpublished_restart") }

type interruptedLoadClose struct {
	persistence.Runs
	shutdown context.CancelFunc
	writes   atomic.Int32
}

func (s *interruptedLoadClose) Publish(context.Context, artifact.PublicationSpec, io.Reader, int64) (artifact.Record, error) {
	s.writes.Add(1)
	s.shutdown()
	return artifact.Record{}, context.Canceled
}

func (s *interruptedLoadClose) RecordLoadPublication(ctx context.Context, op contract.OperationIntent, rec artifact.Record) error {
	if err := s.Runs.RecordLoadPublication(ctx, op, rec); err != nil {
		return err
	}
	if s.writes.Add(1) == 1 {
		return persistence.ErrExecutionWriteUnknown
	}
	return nil
}

// Interrupt exactly after workspace removal, before the step outcome commit.
func (s *interruptedLoadClose) CompleteTrafficStep(_ context.Context, c persistence.TrafficCompletion) error {
	s.shutdown()
	if c.Slot != "summary" || !c.Output.Valid() {
		return errors.New("load did not publish a summary")
	}
	return context.Canceled
}

func verifySummaryRestart(t *testing.T, settings config.DatabaseSettings, db *sql.DB, plan planner.PlanRef, hits *atomic.Int32, unpublished bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	parent, shutdown := context.WithCancel(ctx)
	defer shutdown()
	runs := persistence.Runs{DB: db}
	gate := &runtime.AdmissionGate{}
	_, err := gate.Refresh(parent, runs)
	proxyOK(t, err)
	service, _, stop, err := assembleRecording(parent, runs, gate, settings, &startupRecovery{})
	proxyOK(t, err)
	run := func() persistence.AcceptedRun {
		defer stop()
		rt := service.(*runtime.TrafficRuntime)
		ledger := &interruptedLoadClose{Runs: runs, shutdown: shutdown}
		wantWrites := int32(2)
		if unpublished {
			rt.LoadCollector.Artifacts = ledger
			wantWrites = 1
		} else {
			rt.Store = ledger
		}
		failed := make(chan error, 1)
		rt.ReportError = func(err error) { failed <- err }
		run, err := rt.Submit(ctx, "test:summary-restart", persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest})
		proxyOK(t, err)
		select {
		case err := <-failed:
			if !errors.Is(err, context.Canceled) || ledger.writes.Load() != wantWrites {
				t.Fatalf("did not reach requested interruption: %v", err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return run
	}()
	before := hits.Load()
	if before <= 0 {
		t.Fatal("missing load traffic")
	}
	index := persistence.ArtifactIndex{DB: db}
	attempts, err := runs.RecoveryAttempts(ctx, run.RunID)
	proxyOK(t, err)
	if len(attempts) != 1 || !attempts[0].Reclaimed {
		t.Fatal("missing original terminal receipt")
	}
	if unpublished {
		verifyRecollection(t, ctx, settings, runs, attempts[0], hits, before)
		return
	}
	rec, required, err := runs.OriginalLoadSummary(ctx, attempts[0])
	proxyOK(t, err)
	if !required || !rec.Ref.Valid() {
		t.Fatal("missing publication")
	}
	path := filepath.Join(settings.ArtifactRoot, "objects", rec.Body.Key+".body")
	original, err := os.ReadFile(path)
	proxyOK(t, err)
	restart := func(pending bool) {
		t.Helper()
		gate := &runtime.AdmissionGate{}
		unfinished, err := gate.Refresh(ctx, runs)
		proxyOK(t, err)
		start := &startupRecovery{pending: unfinished}
		_, _, closeService, err := assembleRecording(ctx, runs, gate, settings, start)
		proxyOK(t, err)
		closeService()
		proxyOK(t, start.err)
		var released bool
		var proofs, refs, starts int
		proxyOK(t, db.QueryRowContext(ctx, `SELECT r.slot_released_at IS NOT NULL,
   (SELECT count(*) FROM run_events WHERE run_id=r.run_id AND kind='load_summary_verified'),
   (SELECT count(*) FROM evidence e JOIN artifacts f USING(artifact_id) WHERE e.run_id=r.run_id AND f.file_id=$2 AND f.version=$3 AND e.operation_id=$4),
   (SELECT count(*) FROM run_events WHERE run_id=r.run_id AND kind='execution_call_recorded' AND payload#>>'{call,action}'='start')
   FROM runs r WHERE r.run_id=$1`, run.RunID, rec.Ref.ID, rec.Ref.Version, attempts[0].OperationID).Scan(&released, &proofs, &refs, &starts))
		if released == pending || (len(start.pending) > 0) != pending || proofs != 1 || starts != 1 || hits.Load() != before ||
			pending && refs != 0 || !pending && refs != 1 {
			t.Fatalf("pending=%v released=%v proofs=%d refs=%d starts=%d", pending, released, proofs, refs, starts)
		}
		if pending && !errors.Is(index.BeginCleanup(ctx, rec.Ref), artifact.ErrArtifactInUse) {
			t.Fatal("unresolved producer allowed cleanup")
		}
	}
	assertState := func(want artifact.Availability) {
		t.Helper()
		got, err := index.FindLifecycle(ctx, rec.Ref)
		proxyOK(t, err)
		if got.State != want || got.Body != rec.Body || got.Identity != rec.Identity || got.RequestDigest != rec.RequestDigest {
			t.Fatalf("unexpected summary state %s, want %s with original identity", got.State, want)
		}
	}
	proxyOK(t, os.Rename(path, path+".saved"))
	restart(true)
	assertState(artifact.Missing)
	proxyOK(t, os.WriteFile(path, []byte("unreadable"), 0600))
	restart(true)
	assertState(artifact.Corrupt)
	proxyOK(t, os.WriteFile(path, original, 0600))
	// A readable body cannot replace the version recorded by the original operation.
	var proof []byte
	proxyOK(t, db.QueryRowContext(ctx, `SELECT payload FROM run_events WHERE run_id=$1 AND kind='load_summary_verified'`, run.RunID).Scan(&proof))
	_, err = db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{version}','"other"') WHERE run_id=$1 AND kind='load_summary_verified'`, run.RunID)
	proxyOK(t, err)
	restart(true)
	_, err = db.ExecContext(ctx, `UPDATE run_events SET payload=$2::jsonb WHERE run_id=$1 AND kind='load_summary_verified'`, run.RunID, string(proof))
	proxyOK(t, err)
	restart(false)
	assertState(artifact.Available)
	restart(false)
	var code, status string
	proxyOK(t, db.QueryRowContext(ctx, `SELECT error_code,status FROM step_runs WHERE run_id=$1 AND step_key='load'`, run.RunID).Scan(&code, &status))
	if status != "failed" || code != "recovery_result_unconfirmed" {
		t.Fatalf("evidence recovery implied success: %s %s", status, code)
	}
	active, err := index.HasUnreleasedUses(ctx, rec.Ref)
	proxyOK(t, err)
	if active {
		t.Fatal("terminal producer retained the protection indefinitely")
	}
}

func verifyRecollection(t *testing.T, ctx context.Context, settings config.DatabaseSettings, runs persistence.Runs, a contract.RecoveryAttempt, hits *atomic.Int32, before int32) {
	t.Helper()
	preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
	proxyOK(t, err)
	path := filepath.Join(preview.Load.Execution.Workspace, a.Handle, "outputs", "summary.json")
	original, err := os.ReadFile(path)
	proxyOK(t, err)
	restart := func(pending bool) {
		t.Helper()
		gate := &runtime.AdmissionGate{}
		unfinished, err := gate.Refresh(ctx, runs)
		proxyOK(t, err)
		start := &startupRecovery{pending: unfinished}
		_, _, closeService, err := assembleRecording(ctx, runs, gate, settings, start)
		proxyOK(t, err)
		closeService()
		proxyOK(t, start.err)
		var released bool
		var proofs, files, refs, starts int
		proxyOK(t, runs.DB.QueryRowContext(ctx, `SELECT slot_released_at IS NOT NULL,
 (SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='load_summary_verified'),
 (SELECT count(*) FROM artifacts WHERE producer_attempt=$2 AND producer_output='summary'),
 (SELECT count(*) FROM evidence WHERE run_id=$1 AND operation_id=$3),
 (SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='execution_call_recorded' AND payload#>>'{call,action}'='start')
 FROM runs WHERE run_id=$1`, a.RunID, a.AttemptID, a.OperationID).Scan(&released, &proofs, &files, &refs, &starts))
		want := 1
		if pending {
			want = 0
		}
		if !pending {
			retained, err := os.ReadFile(path)
			proxyOK(t, err)
			if !bytes.Equal(retained, original) {
				t.Fatal("recovery changed the original load summary")
			}
		}
		if released == pending || (len(start.pending) > 0) != pending || starts != 1 || hits.Load() != before || proofs != want || files != want || refs != want {
			t.Fatalf("pending=%v released=%v proofs=%d files=%d references=%d starts=%d", pending, released, proofs, files, refs, starts)
		}
	}
	proxyOK(t, os.Rename(path, path+".saved"))
	restart(true)
	proxyOK(t, os.WriteFile(path, []byte("{"), 0600))
	restart(true)
	proxyOK(t, os.WriteFile(path, original, 0600))
	restart(false)
	restart(false)
	var failure string
	proxyOK(t, runs.DB.QueryRowContext(ctx, `SELECT error_code FROM step_runs WHERE run_id=$1 AND step_key=$2`, a.RunID, a.StepKey).Scan(&failure))
	if failure != "recovery_result_unconfirmed" {
		t.Fatal("republication changed the interrupted load verdict")
	}
}
