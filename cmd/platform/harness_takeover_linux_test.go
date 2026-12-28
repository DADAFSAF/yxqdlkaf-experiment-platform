package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
)

// The test child owns the real listener, instance lock and Runtime. Only the
// remote HTTP task stays in the parent across process death.
func TestTakeoverChild(t *testing.T) {
	root := os.Getenv("PG_V3_CHILD_ROOT")
	if root == "" {
		t.Skip("subprocess only")
	}
	ctx, cancel := signal.NotifyContext(t.Context(), syscall.SIGTERM)
	defer cancel()
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	err := run(ctx, 0, root, false)
	if os.Getenv("PG_V3_EXPECT_LOCKED") == "1" {
		if !errors.Is(err, instance.ErrAlreadyHeld) {
			t.Fatalf("second service started or failed for another reason: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
}

type takeoverChild struct {
	http.Handler
	address string
	cmd     *exec.Cmd
}

func startTakeoverChild(t *testing.T, settings config.DatabaseSettings, root string) *takeoverChild {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTakeoverChild$")
	cmd.Env = []string{
		"PG_V3_CHILD_ROOT=" + root,
		"PROVING_GROUND_DATABASE_URL=" + settings.URL,
		"PROVING_GROUND_RECOVERY_GENERATION=" + settings.Generation,
		"PROVING_GROUND_PREVIEW_BINDINGS=" + settings.PreviewBindingsPath,
		"PROVING_GROUND_ARTIFACT_ROOT=" + settings.ArtifactRoot,
	}
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	})
	decoder := json.NewDecoder(out)
	for {
		var event struct{ Address *net.TCPAddr }
		if err := decoder.Decode(&event); err != nil {
			t.Fatalf("waiting for platform listener: %v", err)
		}
		if event.Address == nil {
			continue
		}
		target := &url.URL{Scheme: "http", Host: event.Address.String()}
		proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(target) }}
		return &takeoverChild{Handler: proxy, address: target.Host, cmd: cmd}
	}
}

func TestRemoteTaskProcessTakeover(t *testing.T) {
	for _, mode := range []string{"start_lost", "kill", "shutdown", "paused", "rollback"} {
		t.Run(mode, func(t *testing.T) { checkProcessTakeover(t, mode) })
	}
}

func checkProcessTakeover(t *testing.T, mode string) {
	upstream := &delayedTask{terminalStatus: "cancelled"}
	blockedPath := "/v1/tasks/" + remoteTaskID + "/cancel"
	lostStart := mode == "start_lost" || mode == "rollback"
	if lostStart {
		blockedPath = "/v1/tasks"
	}
	reached := make(chan struct{}, 1)
	release, unblock := context.WithCancel(t.Context())
	defer unblock()
	settings := remoteTestSettings(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != blockedPath {
			upstream.ServeHTTP(w, r)
			return
		}
		// Apply the remote effect first, then withhold its HTTP response.
		reply := httptest.NewRecorder()
		upstream.ServeHTTP(reply, r)
		select {
		case reached <- struct{}{}:
		default:
		}
		select {
		case <-release.Done():
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(reply.Code)
		_, _ = w.Write(reply.Body.Bytes())
	}))
	_, db, err := configureService(t.Context(), settings, true)
	if db != nil {
		defer db.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	root := settings.StateDir
	old := startTakeoverChild(t, settings, root)
	plan := freezeRemoteTask(t, old)
	body := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
	var accepted, repeat struct {
		ID string `json:"run_id"`
	}
	replayCall(t, old, "runs", "test:original", body, 202, &accepted)
	select {
	case <-reached:
	case <-time.After(8 * time.Second):
		t.Fatalf("task service did not receive %s", blockedPath)
	}
	if mode == "shutdown" {
		if err := old.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		// Wait for HTTP shutdown while the remote stop still owns the worker.
		deadline := time.Now().Add(3 * time.Second)
		for {
			conn, err := net.DialTimeout("tcp4", old.address, 100*time.Millisecond)
			if err != nil {
				break
			}
			conn.Close()
			if time.Now().After(deadline) {
				t.Fatal("listener still open")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if mode == "shutdown" {
		// Start the actual competing controller while the old listener is
		// already gone but its worker still owns the pending stop.
		count := func() int {
			t.Helper()
			var n int
			if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM run_events").Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		before := count()
		deadline, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		duplicate := exec.CommandContext(deadline, os.Args[0], "-test.run=^TestTakeoverChild$")
		duplicate.Env = append(old.cmd.Env, "PG_V3_EXPECT_LOCKED=1")
		if output, err := duplicate.CombinedOutput(); err != nil {
			t.Fatalf("competing controller: %v %s", err, output)
		}
		if count() != before {
			t.Fatal("unexpected write while competing for instance lock")
		}
	}
	if lock, err := instance.TryLock(root); !errors.Is(err, instance.ErrAlreadyHeld) {
		if lock != nil {
			lock.Close()
		}
		t.Fatalf("instance lock not retained during stop: %v", err)
	}
	store := instance.IntakeStore{Root: root, Generation: settings.Generation}
	var originalOperation string
	if mode == "rollback" {
		originalOperation = rollbackOperation(t, db, accepted.ID)
		useInitializationSettings(t, settings)
	}
	if mode == "paused" || mode == "rollback" {
		if _, err := store.Update("pause"); err != nil {
			t.Fatal(err)
		}
		checkDeploymentPause(t, old, body)
	}
	if mode != "shutdown" {
		if err := old.cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		err = old.cmd.Wait()
		if err == nil || old.cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			t.Fatalf("unexpected exit: %v", err)
		}
		unblock()
	} else {
		unblock()
		if err := old.cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	var receipts int
	err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM run_events
        WHERE run_id=$1 AND kind='execution_receipt_recorded' AND payload #>> '{fact,call,action}' IN ('start','stop')`, accepted.ID).Scan(&receipts)
	wantReceipts := map[string]int{"start_lost": 0, "kill": 1, "shutdown": 2, "paused": 1, "rollback": 0}
	if err != nil || receipts != wantReceipts[mode] {
		t.Fatalf("committed start/stop receipts=%d, want %d: %v", receipts, wantReceipts[mode], err)
	}
	if mode == "rollback" {
		if err := run(t.Context(), 0, root, true); err == nil {
			t.Fatal("migration allowed despite unresolved external start")
		}
		if rollbackOperation(t, db, accepted.ID) != originalOperation {
			t.Fatal("lost original operation during rollback")
		}
	}
	current := startTakeoverChild(t, settings, root)
	replayCall(t, current, "runs", "test:original", body, 202, &repeat)
	if accepted.ID == "" || repeat.ID != accepted.ID {
		t.Fatal("original submission identity lost")
	}
	replayCall(t, current, "runs", "test:blocked", body, 503, nil)
	path := "runs/" + accepted.ID
	replayCall(t, current, path+"/report", "", nil, 409, nil)
	if mode == "rollback" {
		checkDeploymentPause(t, current, body)
		if rollbackOperation(t, db, repeat.ID) != originalOperation {
			t.Fatal("handoff replaced the original operation")
		}
	}
	if lostStart {
		var isolated bool
		err = db.QueryRowContext(t.Context(), `SELECT r.finished_at IS NULL AND r.slot_released_at IS NULL
            AND a.external_handle IS NULL AND NOT EXISTS (
                SELECT 1 FROM run_events e WHERE e.run_id=r.run_id AND e.kind='execution_call_recorded'
                AND e.payload #>> '{call,action}' IN ('inspect','stop') AND COALESCE(e.payload #>> '{call,handle}','') NOT LIKE 'lookup:%')
            FROM runs r JOIN attempts a USING(run_id) WHERE r.run_id=$1`, accepted.ID).Scan(&isolated)
		if err != nil || !isolated || upstream.lookups.Load() != 1 || upstream.started.Load() != 1 || upstream.stops.Load() != 0 {
			t.Fatalf("unresolved start: isolated=%v starts=%d stops=%d error=%v", isolated, upstream.started.Load(), upstream.stops.Load(), err)
		}
		return
	}
	upstream.confirmed.Store(true)
	review := reviewOriginalTask(t, current, db, accepted.ID)
	if review.State != "confirmed" {
		t.Fatalf("original task not released: %+v", review)
	}
	verifyTimeoutReport(t, current, path, "cancelled")
	if upstream.started.Load() != 1 || upstream.stops.Load() != 1 {
		t.Fatalf("starts=%d stops=%d", upstream.started.Load(), upstream.stops.Load())
	}
	var starts, stops, finished int
	err = db.QueryRowContext(t.Context(), `SELECT
        count(*) FILTER(WHERE payload#>>'{call,action}'='start'),
        count(*) FILTER(WHERE payload#>>'{call,action}'='stop'),
        count(*) FILTER(WHERE kind='run_finished')
        FROM run_events WHERE run_id=$1`, accepted.ID).Scan(&starts, &stops, &finished)
	if err != nil || starts != 1 || stops != 1 || finished != 1 {
		t.Fatalf("original events: %d %d %d %v", starts, stops, finished, err)
	}
	if mode == "paused" {
		checkDeploymentPause(t, current, body)
		checkUnavailableIntake(t, current, root, body, accepted.ID)
		if _, err := store.Update("open"); err != nil {
			t.Fatal(err)
		}
	}
	// The rejected key was never admitted. Only explicit resubmission after
	// verified release can create a different Run.
	var next struct {
		ID string `json:"run_id"`
	}
	replayCall(t, current, "runs", "test:blocked", body, 202, &next)
	if next.ID == "" || next.ID == accepted.ID {
		t.Fatal("no fresh Run after release")
	}
}

func checkDeploymentPause(t *testing.T, child *takeoverChild, body map[string]string) {
	t.Helper()
	w := httptest.NewRecorder()
	child.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	var response struct {
		Intake struct {
			Confirmed bool `json:"pause_confirmed"`
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || !response.Intake.Confirmed {
		t.Fatalf("pause not acknowledged: %d %s", w.Code, w.Body.String())
	}
	var problem struct{ Code string }
	replayCall(t, child, "runs", "test:blocked", body, 503, &problem)
	if problem.Code != "run_intake_paused" {
		t.Fatalf("pause lost: %s", problem.Code)
	}
}

// Corrupt only the isolated test deployment after a completed Run. Historical
// lookup must survive both a missing decision and a torn deployment record.
func checkUnavailableIntake(t *testing.T, child *takeoverChild, root string, body map[string]string, original string) {
	t.Helper()
	file := filepath.Join(root, "deployment", "intake.json")
	saved, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(file); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		w := httptest.NewRecorder()
		child.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("unverified readiness: %d %s", w.Code, w.Body.String())
		}
		var prior struct {
			ID string `json:"run_id"`
		}
		replayCall(t, child, "runs", "test:original", body, 202, &prior)
		if prior.ID != original {
			t.Fatal("lost original Run")
		}
		var denied struct{ Code string }
		replayCall(t, child, "runs", "test:blocked", body, 503, &denied)
		if denied.Code != "run_intake_paused" {
			t.Fatal(denied.Code)
		}
	}
	check()
	if err = os.WriteFile(file, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	check()
	if err = os.WriteFile(file, saved, 0600); err != nil {
		t.Fatal(err)
	}
}
