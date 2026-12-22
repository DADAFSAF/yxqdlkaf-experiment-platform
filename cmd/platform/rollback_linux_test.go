package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func useInitializationSettings(t *testing.T, s config.DatabaseSettings) {
	t.Helper()
	for _, key := range []string{"CONSOLE_ORIGIN", "READ_ONLY", "RESTORE_SCENARIO_TEST", "RESTORED_ARTIFACT_ROOT", "RESTORED_MANIFEST_SHA256"} {
		t.Setenv("PROVING_GROUND_"+key, "")
	}
	t.Setenv("PROVING_GROUND_DATABASE_URL", s.URL)
	t.Setenv("PROVING_GROUND_RECOVERY_GENERATION", s.Generation)
}

// Run only against the disposable PG_V3_TEST_DATABASE_URL schema. The child
// takes the production listener and instance lock. No external task is expected.
func TestRollbackBeforeBusiness(t *testing.T) {
	upstream := &delayedHarness{}
	s := harnessTestSettings(t, upstream)
	s.StateDir = t.TempDir()
	useInitializationSettings(t, s)
	cfg, err := pgx.ParseConfig(s.URL)
	if err != nil {
		t.Fatal("invalid test database")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	store := instance.IntakeStore{Root: s.StateDir, Generation: s.Generation}
	initialize := func() error { return run(t.Context(), 0, s.StateDir, true) }
	if err := initialize(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing intake: %v", err)
	}
	for _, action := range []string{"init", "open"} {
		if _, err := store.Update(action); err != nil {
			t.Fatal(err)
		}
	}
	if err := initialize(); err == nil {
		t.Fatal("open intake allowed migration")
	}
	var untouched bool
	if err := db.QueryRow("SELECT to_regclass('platform_schema_migrations') IS NULL").Scan(&untouched); err != nil || !untouched {
		t.Fatal("schema created before pause", err)
	}
	if _, err = store.Update("pause"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROVING_GROUND_RECOVERY_GENERATION", "other")
	if err := initialize(); !errors.Is(err, instance.ErrGenerationMismatch) {
		t.Fatal("wrong generation", err)
	}
	t.Setenv("PROVING_GROUND_RECOVERY_GENERATION", s.Generation)
	if err := initialize(); err != nil {
		t.Fatal(err)
	}
	before := emptyBusinessLedger(t, db)
	checkMaintenanceExclusion(t, s, db, store)
	old := startTakeoverChild(t, s, s.StateDir)
	// Check readiness without creating a scenario or freezing a plan.
	response := httptest.NewRecorder()
	old.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	var status struct {
		Intake struct {
			Confirmed bool `json:"pause_confirmed"`
			Busy      bool `json:"busy"`
		}
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &status) != nil || !status.Intake.Confirmed || status.Intake.Busy {
		t.Fatal(response.Body.String())
	}
	if err := initialize(); !errors.Is(err, instance.ErrAlreadyHeld) {
		t.Fatal("live paused writer was not excluded", err)
	}
	if err := old.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := old.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := initialize(); err != nil {
		t.Fatal(err)
	}
	if after := emptyBusinessLedger(t, db); after != before || upstream.started.Load() != 0 || upstream.stops.Load() != 0 {
		t.Fatal("schema-only rollback changed the evidence")
	}
	if state, err := store.Read(); err != nil || state.Intake != "paused" {
		t.Fatal(state, err)
	}
	t.Logf("writer stopped, schema retained, no business or tool effects, intake paused, ledger %s", before)
}

func emptyBusinessLedger(t *testing.T, db *sql.DB) string {
	t.Helper()
	if err := persistence.CheckDeployment(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var ledger string
	var empty bool
	err := db.QueryRow(`SELECT string_agg(version::text||':'||sha256||':'||xmin::text,',' ORDER BY version),
 NOT EXISTS(SELECT 1 FROM scenario_versions UNION ALL SELECT 1 FROM plans UNION ALL SELECT 1 FROM requests
 UNION ALL SELECT 1 FROM runs UNION ALL SELECT 1 FROM attempts UNION ALL SELECT 1 FROM run_events
 UNION ALL SELECT 1 FROM artifacts UNION ALL SELECT 1 FROM retrospectives)
 FROM platform_schema_migrations`).Scan(&ledger, &empty)
	if err != nil || !empty || ledger == "" {
		t.Fatal("expected only migration history", err)
	}
	return ledger
}

func checkMaintenanceExclusion(t *testing.T, s config.DatabaseSettings, db *sql.DB, store instance.IntakeStore) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("LOCK TABLE platform_schema_migrations IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- run(ctx, 0, s.StateDir, true)
	}()
	defer func() { cancel(); <-done }()
	waitForTableLock(t, db, done, "platform_schema_migrations")
	if _, err := store.Update("open"); !errors.Is(err, instance.ErrAlreadyHeld) {
		t.Fatalf("concurrent open: %v", err)
	}
	if err := run(ctx, 0, s.StateDir, true); !errors.Is(err, instance.ErrAlreadyHeld) {
		t.Fatalf("competing migration: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func rollbackOperation(t *testing.T, db *sql.DB, runID string) string {
	t.Helper()
	var operation string
	var count, version int
	err := db.QueryRow(`SELECT min(a.operation_id),count(*),(SELECT max(version) FROM platform_schema_migrations)
 FROM attempts a JOIN requests q USING(run_id)
 WHERE a.run_id=$1 AND q.operation='submit' AND q.idem_key='test:original'`, runID).Scan(&operation, &count, &version)
	if err != nil || count != 1 || operation == "" {
		t.Fatal("original operation not unique", count, err)
	}
	t.Logf("preserve schema %d, Run %s, unresolved operation %s", version, runID, operation)
	return operation
}
