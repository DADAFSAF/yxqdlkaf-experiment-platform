package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestK6ResetReservation(t *testing.T) { testK6(t, "reset_reservation") }

type lostResetCommit struct {
	persistence.Runs
	writes int
}

func (l *lostResetCommit) StoreReset(ctx context.Context, b persistence.ResetPreparation) error {
	l.writes++
	if err := l.Runs.StoreReset(ctx, b); err != nil {
		return err
	}
	return persistence.ErrExecutionWriteUnknown
}

func verifyResetReservation(t *testing.T, settings config.DatabaseSettings, db *sql.DB, ref planner.PlanRef, hits *atomic.Int32, endpoint *resetEndpoint) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	runs := persistence.Runs{DB: db}
	gate := &runtime.AdmissionGate{}
	_, err := gate.Refresh(ctx, runs)
	proxyOK(t, err)
	service, _, closeService, err := assembleRecording(ctx, runs, gate, settings, &startupRecovery{})
	proxyOK(t, err)
	defer closeService()
	rt := service.(*runtime.TrafficRuntime)
	// Only this fixture may admit the loopback producer.
	if rt.Resets.Handoff != nil {
		t.Fatal("unexpected handoff registration")
	}
	check := rt.CheckPlan
	rt.CheckPlan = func(ctx context.Context, plan planner.Snapshot) error {
		if plan.Execution.Reset == nil || plan.Execution.Eligibility != planner.PreviewOnly {
			return errors.New("reset fixture requires a preview-only reset plan")
		}
		// Validate just the load producer on a local copy. The stored plan
		// stays preview-only and the production entry must still reject it.
		plan.Execution.Reset = nil
		plan.Execution.Eligibility = planner.Executable
		return check(ctx, plan)
	}
	plan, err := rt.Plans.Find(ctx, ref.ID)
	proxyOK(t, err)
	if !errors.Is(check(ctx, plan), runtime.ErrUnsupportedPlan) {
		t.Fatal("production gate accepted a reset plan")
	}
	if endpoint != nil {
		rt.Resets.Handoff, err = fixtureHandoff(runs, plan, endpoint)
		proxyOK(t, err)
	}
	stage := *rt.Resets
	binding := plan.Execution.Reset.BindingSHA256
	stage.VerifySite = func(_ context.Context, id string, plan planner.Snapshot, _ contract.RecoveryAttempt) (contract.ResetClearance, error) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		return contract.ResetClearance{RunID: id, PlanDigest: plan.Digest, BindingSHA256: binding, CheckedAt: now, ValidUntil: now.Add(time.Minute), Proof: contract.Ref{ID: "fixture-clearance", Version: "v1"}}, nil
	}
	lost := &lostResetCommit{Runs: runs}
	rt.Resets.Store = lost
	ready := make(chan struct{})
	proceed := make(chan struct{})
	var checks atomic.Int32
	rt.Resets.VerifySite = func(ctx context.Context, id string, plan planner.Snapshot, a contract.RecoveryAttempt) (contract.ResetClearance, error) {
		if n := checks.Add(1); n > 1 {
			c, err := stage.VerifySite(ctx, id, plan, a)
			if endpoint != nil && endpoint.mode == "reset_handoff_review" && n == 3 {
				return c, runs.MarkReview(ctx, id)
			}
			if endpoint != nil && endpoint.mode == "reset_handoff_swap" && n == 3 {
				c.BindingSHA256 = "replaced"
			}
			return c, err
		}
		close(ready)
		select {
		case <-ctx.Done():
			return contract.ResetClearance{}, ctx.Err()
		case <-proceed:
			return stage.VerifySite(ctx, id, plan, a)
		}
	}
	failed := make(chan error, 1)
	rt.ReportError = func(err error) { failed <- err }
	run, err := rt.Submit(ctx, "test:reservation", persistence.Submission{PlanID: ref.ID, PlanDigest: ref.Digest})
	proxyOK(t, err)
	select {
	case <-ready:
	case err := <-failed:
		t.Fatalf("did not reach site check: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	before := hits.Load()
	if before == 0 {
		t.Fatal("loopback load did not run")
	}
	verify := func(count int) {
		t.Helper()
		var attempts, uses, events, calls int
		var isolated bool
		proxyOK(t, db.QueryRowContext(ctx, `SELECT slot_released_at IS NULL AND finished_at IS NULL,
 (SELECT count(*) FROM attempts WHERE run_id=$1 AND operation_type='reset'),
 (SELECT count(*) FROM artifact_uses WHERE run_id=$1 AND released_at IS NULL),
 (SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='reset_intent_recorded'),
 (SELECT count(*) FROM run_events e JOIN attempts a USING(run_id,step_key,attempt_id) WHERE e.run_id=$1 AND e.kind='execution_call_recorded' AND e.payload#>>'{call,action}'='start' AND a.operation_type='reset')
 FROM runs WHERE run_id=$1`, run.RunID).Scan(&isolated, &attempts, &uses, &events, &calls))
		wantCalls := 0
		if endpoint != nil {
			wantCalls = count
		}
		if attempts != count || uses != count || events != count || calls != wantCalls || !isolated || before != hits.Load() {
			t.Fatalf("isolated=%v attempts=%d uses=%d events=%d calls=%d", isolated, attempts, uses, events, calls)
		}
	}
	verify(0)
	prepare := func() error { return stage.Prepare(ctx, run.RunID, plan) }
	binding = "other"
	if err := prepare(); !errors.Is(err, persistence.ErrResetPending) {
		t.Fatalf("wrong target: %v", err)
	}
	binding = plan.Execution.Reset.BindingSHA256
	verify(0)
	var seq int64
	var body []byte
	proxyOK(t, db.QueryRowContext(ctx, `SELECT seq,payload FROM run_events WHERE run_id=$1 AND kind='load_observation' ORDER BY seq DESC LIMIT 1`, run.RunID).Scan(&seq, &body))
	_, err = db.ExecContext(ctx, `UPDATE run_events SET payload=jsonb_set(payload,'{starts}','12345') WHERE run_id=$1 AND seq=$2`, run.RunID, seq)
	proxyOK(t, err)
	if err := prepare(); !errors.Is(err, persistence.ErrResetPending) {
		t.Fatalf("changed evidence: %v", err)
	}
	verify(0)
	_, err = db.ExecContext(ctx, `UPDATE run_events SET payload=$3::jsonb WHERE run_id=$1 AND seq=$2`, run.RunID, seq, string(body))
	proxyOK(t, err)
	if endpoint == nil {
		const replaceSlot = `UPDATE evidence SET source_ref=jsonb_set(source_ref,'{output}',to_jsonb($2::text))
 WHERE run_id=$1 AND artifact_id IN (SELECT artifact_id FROM artifacts WHERE producer_run=$1 AND producer_output='summary')`
		_, err = db.ExecContext(ctx, replaceSlot, run.RunID, "other")
		proxyOK(t, err)
		if err := prepare(); !errors.Is(err, persistence.ErrResetPending) {
			t.Fatalf("mismatched summary evidence slot: %v", err)
		}
		verify(0)
		_, err = db.ExecContext(ctx, replaceSlot, run.RunID, "summary")
		proxyOK(t, err)
	}
	// Fail the last write after the attempt and hold have been inserted.
	_, err = db.ExecContext(ctx, `ALTER TABLE run_events ADD CONSTRAINT reject_reset_test CHECK(kind<>'reset_intent_recorded') NOT VALID`)
	proxyOK(t, err)
	writeErr := prepare()
	_, err = db.ExecContext(ctx, `ALTER TABLE run_events DROP CONSTRAINT reject_reset_test`)
	proxyOK(t, err)
	if writeErr == nil || errors.Is(writeErr, persistence.ErrResetPending) {
		t.Fatalf("expected event failure: %v", writeErr)
	}
	verify(0)
	if endpoint != nil {
		switch endpoint.mode {
		case "reset_handoff_ack_blocked":
			_, err = db.ExecContext(ctx, `ALTER TABLE run_events ADD CONSTRAINT reject_start_ack CHECK(kind<>'execution_receipt_recorded' OR payload#>>'{fact,call,action}'<>'start') NOT VALID`)
			proxyOK(t, err)
			defer db.ExecContext(ctx, "ALTER TABLE run_events DROP CONSTRAINT reject_start_ack")
		case "reset_handoff_result_blocked":
			_, err = db.ExecContext(ctx, `ALTER TABLE run_events ADD CONSTRAINT reject_result CHECK(kind<>'execution_receipt_recorded' OR payload#>>'{fact,snapshot,RemoteStatus}'<>'ready') NOT VALID`)
			proxyOK(t, err)
			defer db.ExecContext(ctx, "ALTER TABLE run_events DROP CONSTRAINT reject_result")
		}
	}
	if endpoint != nil && endpoint.release != "" {
		verifyRelease(t, ctx, db, rt, endpoint, run.RunID, proceed, failed, &checks)
		return
	}
	close(proceed)
	select {
	case err := <-failed:
		t.Logf("cleanup: %v", err)
		if !errors.Is(err, persistence.ErrResetPending) {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	verify(1)
	if endpoint != nil {
		endpoint.verifyResult(t, db, run.RunID, false)
	}
	stage.VerifySite = nil
	proxyOK(t, prepare())
	if lost.writes != 1 {
		t.Fatal("ambiguous transaction resubmitted")
	}
	u, err := runs.ResetUse(ctx, run.RunID)
	proxyOK(t, err)
	var original []byte
	proxyOK(t, db.QueryRowContext(ctx, `SELECT payload->'call' FROM run_events
 WHERE run_id=$1 AND kind='execution_call_recorded' AND payload#>>'{call,action}'='start'`, run.RunID).Scan(&original))
	var late contract.ExecutionCall
	proxyOK(t, json.Unmarshal(original, &late))
	late.RequestID = "late-start"
	if err := runs.RecordCall(ctx, late); !errors.Is(err, persistence.ErrResetPending) {
		t.Fatalf("late start after reservation: %v", err)
	}
	index := persistence.ArtifactIndex{DB: db}
	if !errors.Is(index.BeginCleanup(ctx, u.Ref), artifact.ErrArtifactInUse) {
		t.Fatal("cleanup accepted")
	}
	pending, err := (&runtime.AdmissionGate{}).Refresh(ctx, runs)
	proxyOK(t, err)
	recovery := runtime.TrafficRecovery{Policies: rt.Policies, Plans: rt.Plans, Store: runs, Resets: &runtime.ResetStage{Store: runs, Lifecycle: rt.Lifecycle, Index: index, Handoff: rt.Resets.Handoff}}
	if err := recovery.Sweep(ctx, pending); !errors.Is(err, persistence.ErrResetPending) {
		t.Fatalf("restart lost original reservation: %v", err)
	}
	verify(1)
	if endpoint != nil {
		endpoint.verify(t, db, run.RunID, checks.Load())
		endpoint.verifyResult(t, db, run.RunID, true)
		if endpoint.mode == "reset_handoff" {
			_, err = db.ExecContext(ctx, `UPDATE attempts SET external_handle=to_jsonb('other'::text) WHERE attempt_id=$1`, u.AttemptID)
			proxyOK(t, err)
			if !errors.Is(prepare(), persistence.ErrReceiptConflict) {
				t.Fatal("accepted conflicting reset handle")
			}
			pending, err = (&runtime.AdmissionGate{}).Refresh(ctx, runs)
			proxyOK(t, err)
			if err := recovery.Sweep(ctx, pending); !errors.Is(err, persistence.ErrReceiptConflict) {
				t.Fatalf("accepted conflicting reset on recovery: %v", err)
			}
			_, err = db.ExecContext(ctx, `UPDATE attempts SET external_handle=to_jsonb($2::text) WHERE attempt_id=$1`, u.AttemptID, fixtureResetHandle)
			proxyOK(t, err)
			pending, err = (&runtime.AdmissionGate{}).Refresh(ctx, runs)
			proxyOK(t, err)
			endpoint.verify(t, db, run.RunID, checks.Load())
		}
	}
	// Once the intent exists, loss of protection must never recreate it.
	_, err = db.ExecContext(ctx, `UPDATE artifact_uses SET released_at=now(),release_reason='{}'::jsonb WHERE attempt_id=$1`, u.AttemptID)
	proxyOK(t, err)
	if err := recovery.Sweep(ctx, pending); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("early release not detected: %v", err)
	}
	if err := prepare(); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing protection triggered a new intent: %v", err)
	}
	if hits.Load() != before || lost.writes != 1 {
		t.Fatal("lost protection triggered redispatch")
	}
}

func TestK6ResetHandoff(t *testing.T) {
	for _, mode := range []string{"reset_handoff", "reset_handoff_lost", "reset_handoff_swap", "reset_handoff_review", "reset_handoff_disconnect", "reset_handoff_failed", "reset_handoff_mixed", "reset_handoff_mount_lost", "reset_handoff_reused", "reset_handoff_ack_blocked", "reset_handoff_result_blocked"} {
		t.Run(mode, func(t *testing.T) { testK6(t, mode) })
	}
}

type resetEndpoint struct {
	release                            string
	origin, mode                       string
	posts, queries, mounts, mountReads atomic.Int32
}

const fixtureResetHandle = "abcdef0123456789abcdef0123456789"

func newResetEndpoint(t *testing.T, db *sql.DB, mode string) *resetEndpoint {
	e := &resetEndpoint{mode: mode}
	if name, ok := strings.CutPrefix(mode, "reset_handoff_release_"); ok {
		e.mode = "reset_handoff"
		e.release = name
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err == nil && r.Method == "POST" && r.RequestURI == "/infra/api/deployment-machines/reset" && e.mount(t, db, w, r, string(raw)) {
			return
		}
		if err == nil && r.Method == "POST" && r.RequestURI == "/infra/api/deployment-machines/reset" && string(raw) == `{"machine_id":"fixture","action":"result","run_id":"`+fixtureResetHandle+`"}` {
			e.result(t, db, w, r)
			return
		}
		if e.posts.Add(1) != 1 || err != nil || r.Method != "POST" || r.RequestURI != "/infra/api/deployment-machines/reset" ||
			string(raw) != `{"machine_id":"fixture","action":"reset"}` {
			t.Errorf("unexpected reset: %s %s %s", r.Method, r.RequestURI, raw)
		}
		var recorded int
		err = db.QueryRowContext(r.Context(), `SELECT count(*) FROM attempts a JOIN run_events e USING(run_id,step_key,attempt_id)
 JOIN artifact_uses u USING(run_id,step_key,attempt_id) WHERE a.operation_type='reset' AND e.kind='execution_call_recorded'
 AND u.released_at IS NULL AND a.external_handle IS NULL`).Scan(&recorded)
		if err != nil || recorded != 1 {
			t.Errorf("reset sent before recording: %v %d", err, recorded)
		}
		if mode == "reset_handoff_lost" {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"run_id":"`+fixtureResetHandle+`"}`)
	}))
	t.Cleanup(srv.Close)
	e.origin = srv.URL
	return e
}

func (e *resetEndpoint) verify(t *testing.T, db *sql.DB, run string, checks int32) {
	t.Helper()
	if e.mode == "reset_handoff_ack_blocked" {
		var clean bool
		proxyOK(t, db.QueryRowContext(t.Context(), `SELECT external_handle IS NULL AND NOT EXISTS(
 SELECT 1 FROM run_events e WHERE e.attempt_id=a.attempt_id AND e.kind='execution_receipt_recorded')
 FROM attempts a WHERE run_id=$1 AND operation_type='reset'`, run).Scan(&clean))
		if !clean || e.posts.Load() != 1 || e.queries.Load() != 0 {
			t.Fatal("query before durable start receipt")
		}
		return
	}
	var delivery contract.Delivery
	var handle, reported string
	var count int
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT count(*) OVER(),coalesce(a.external_handle#>>'{}',''),e.payload#>>'{fact,delivery}',coalesce(e.payload#>>'{fact,start_handle}','')
 FROM attempts a JOIN run_events e USING(run_id,step_key,attempt_id)
 WHERE a.run_id=$1 AND a.operation_type='reset' AND e.kind='execution_receipt_recorded' AND e.payload#>>'{fact,call,action}'='start'`, run).Scan(&count, &handle, &delivery, &reported))
	want, expected, posts := contract.Dispatched, fixtureResetHandle, int32(1)
	switch e.mode {
	case "reset_handoff_swap", "reset_handoff_review":
		want, expected, posts = contract.NotDispatched, "", 0
	case "reset_handoff_lost":
		want, expected = contract.DispatchUnknown, ""
	}
	wantChecks := int32(3)
	if e.mode == "reset_handoff" || e.mode == "reset_handoff_mount_lost" || e.mode == "reset_handoff_reused" {
		wantChecks = 5
	}
	if count != 1 || delivery != want || handle != expected || reported != expected || e.posts.Load() != posts || checks != wantChecks {
		t.Fatalf("count=%d delivery=%s handle=%q reported=%q posts=%d checks=%d", count, delivery, handle, reported, e.posts.Load(), checks)
	}
}

func (e *resetEndpoint) result(t *testing.T, db *sql.DB, w http.ResponseWriter, r *http.Request) {
	n := e.queries.Add(1)
	var count int
	err := db.QueryRowContext(r.Context(), `SELECT count(*) FROM attempts a JOIN run_events q USING(run_id,step_key,attempt_id)
 JOIN run_events ack USING(run_id,step_key,attempt_id)
 WHERE a.operation_type='reset' AND a.external_handle=to_jsonb($1::text)
 AND q.kind='execution_call_recorded' AND q.payload#>>'{call,action}'='inspect'
 AND q.payload#>>'{call,handle}'=$1 AND ack.kind='execution_receipt_recorded'
 AND ack.payload#>>'{fact,start_handle}'=$1 AND ack.seq<q.seq`, fixtureResetHandle).Scan(&count)
	if err != nil || count != int(n) {
		t.Errorf("inspect before durable acceptance or call count=%d n=%d err=%v", count, n, err)
	}
	status := `{"status":"ready"}`
	switch e.mode {
	case "reset_handoff":
		if n == 1 {
			status = `{"status":"pending"}`
		}
	case "reset_handoff_mount_lost", "reset_handoff_reused", "reset_handoff_result_blocked":
	case "reset_handoff_disconnect":
		if n == 1 {
			panic(http.ErrAbortHandler)
		}
	case "reset_handoff_failed":
		status = `{"status":"failed","reason":"execution_failed"}`
	case "reset_handoff_mixed":
		status = `{"status":"ready","mount_status":{"status":"ready"}}`
	default:
		t.Errorf("unexpected query for %s", e.mode)
	}
	_, _ = io.WriteString(w, status)
}

func (e *resetEndpoint) verifyResult(t *testing.T, db *sql.DB, run string, recovery bool) {
	t.Helper()
	e.verifyMount(t, db, run)
	var queries, ready, pending, failed, unknown int
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT count(*),
 count(*) FILTER(WHERE e.payload#>>'{fact,snapshot,RemoteStatus}'='ready'),
 count(*) FILTER(WHERE e.payload#>>'{fact,snapshot,RemoteStatus}'='pending'),
 count(*) FILTER(WHERE e.payload#>>'{fact,snapshot,RemoteStatus}'='failed'),
 count(*) FILTER(WHERE e.payload#>>'{fact,delivery}'='unknown')
 FROM run_events e JOIN attempts a USING(run_id,step_key,attempt_id)
 WHERE e.run_id=$1 AND a.operation_type='reset' AND e.kind='execution_receipt_recorded' AND e.payload#>>'{fact,call,action}'='inspect'`, run).Scan(&queries, &ready, &pending, &failed, &unknown))
	if e.mode == "reset_handoff_result_blocked" {
		expected := int32(1)
		if recovery {
			expected++
		}
		if e.queries.Load() != expected || queries != 0 || e.mounts.Load() != 0 {
			t.Fatalf("result write failure queries=%d receipts=%d mounts=%d", e.queries.Load(), queries, e.mounts.Load())
		}
		return
	}
	var want [4]int
	switch e.mode {
	case "reset_handoff":
		want = [4]int{1, 1, 0, 0}
	case "reset_handoff_mount_lost", "reset_handoff_reused":
		want[0] = 1
	case "reset_handoff_failed":
		want[2] = 1
	case "reset_handoff_disconnect":
		want[3] = 1
		if recovery {
			want[0] = 1
		}
	case "reset_handoff_mixed":
		want[3] = 1
		if recovery {
			want[3]++
		}
	}
	if got := [4]int{ready, pending, failed, unknown}; got != want || queries != ready+pending+failed+unknown || int(e.queries.Load()) != queries {
		t.Fatalf("recovery=%v results=%v expected=%v queries=%d db=%d", recovery, got, want, e.queries.Load(), queries)
	}
}

const fixtureMountHandle = "0123456789abcdef0123456789abcdef"

func (e *resetEndpoint) mount(t *testing.T, db *sql.DB, w http.ResponseWriter, r *http.Request, body string) bool {
	switch body {
	case `{"machine_id":"fixture","action":"check_mount"}`:
		var n int
		err := db.QueryRowContext(r.Context(), `SELECT count(*) FROM attempts a JOIN run_events intent USING(run_id,step_key,attempt_id)
 JOIN run_events req USING(run_id,step_key,attempt_id)
 JOIN run_events done ON done.run_id=a.run_id AND done.attempt_id=intent.payload->>'reset_attempt'
 WHERE a.operation_type='check_mount' AND a.intent#>>'{intent,payload,action}'='check_mount'
 AND intent.kind='check_mount_intent_recorded' AND req.kind='execution_call_recorded'
 AND done.kind='execution_receipt_recorded' AND done.payload#>>'{fact,snapshot,RemoteStatus}'='ready'
 AND done.internal_request_id=intent.payload->>'reset_result_request'
 AND done.seq<intent.seq AND intent.seq<req.seq`).Scan(&n)
		if e.mounts.Add(1) != 1 || err != nil || n != 1 {
			t.Errorf("mount before durable completion and own call: n=%d err=%v", n, err)
		}
		if e.mode == "reset_handoff_mount_lost" {
			panic(http.ErrAbortHandler)
		}
		id := fixtureMountHandle
		if e.mode == "reset_handoff_reused" {
			id = fixtureResetHandle
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"run_id":"`+id+`"}`)
		return true
	case `{"machine_id":"fixture","action":"result","run_id":"` + fixtureMountHandle + `"}`:
		if e.mountReads.Add(1) != 1 || e.mounts.Load() != 1 {
			t.Error("unexpected mount query")
		}
		_, _ = io.WriteString(w, `{"status":"ready","mount_status":{"status":"root_lvm","checked_at":"`+time.Now().UTC().Format(time.RFC3339Nano)+`","health":{"status":"healthy"},"mounts":{"/":{"source":"/dev/test","exists":true,"lvm":true,"target":"/","fstype":"ext4","uuid":"root"}}}}`)
		return true
	}
	return false
}

func (e *resetEndpoint) verifyMount(t *testing.T, db *sql.DB, run string) {
	t.Helper()
	var want, reads int32
	switch e.mode {
	case "reset_handoff":
		want, reads = 1, 1
	case "reset_handoff_mount_lost", "reset_handoff_reused":
		want = 1
	}
	rootUUID := "root"
	if e.release == "changed_receipt" {
		rootUUID = "other"
	}
	var attempts, results int32
	proxyOK(t, db.QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM attempts WHERE run_id=$1 AND operation_type='check_mount'),
 (SELECT count(*) FROM attempts a JOIN run_events q USING(run_id,step_key,attempt_id)
 WHERE a.run_id=$1 AND a.operation_type='check_mount' AND q.kind='execution_receipt_recorded'
 AND q.payload#>>'{fact,call,handle}'=$2 AND q.payload#>>'{fact,snapshot,Mount,health}'='healthy'
 AND q.payload#>>'{fact,snapshot,Mount,root_lvm}'='true' AND q.payload#>>'{fact,snapshot,Mount,status}'='root_lvm' AND q.payload#>>'{fact,snapshot,Mount,root_uuid}'=$3
 AND q.payload#>>'{fact,snapshot,Reclaimed}'='false')`, run, fixtureMountHandle, rootUUID).Scan(&attempts, &results))
	if attempts != want || results != reads || e.mounts.Load() != want || e.mountReads.Load() != reads {
		t.Fatalf("mount attempts=%d results=%d requests=%d reads=%d", attempts, results, e.mounts.Load(), e.mountReads.Load())
	}
}
