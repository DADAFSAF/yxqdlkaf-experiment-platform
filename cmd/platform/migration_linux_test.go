package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Force the original 006 transaction to roll back, then resume from its
// unmodified 005 predecessor. All objects live in disposable test schemas.
func TestMigrationProtectsPreviousBatch(t *testing.T) {
	target := os.Getenv("PG_V3_RESTORE_TEST_DATABASE_URL")
	if target == "" {
		t.Skip("requires a disposable restore database and PostgreSQL clients")
	}
	s := harnessTestSettings(t, http.NotFoundHandler())
	useInitializationSettings(t, s)
	t.Setenv("PROVING_GROUND_BACKUP_ROOT", "")
	t.Setenv("PROVING_GROUND_RECORDING_EXECUTION", "")
	t.Setenv("PROVING_GROUND_ARTIFACT_ROOT", s.ArtifactRoot)
	store := instance.IntakeStore{Root: s.StateDir, Generation: s.Generation}
	if _, err := store.Update("pause"); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(s.URL)
	if err != nil {
		t.Fatal("invalid fixture")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE artifacts_uploaded_samples (fixture integer)"); err != nil {
		t.Fatal(err)
	}
	initialize := func() error { return run(t.Context(), 0, s.StateDir, true) }
	if err := initialize(); err == nil {
		t.Fatal("batch 006 unexpectedly succeeded")
	}
	// A candidate with an incompatible schema may only serve probes.
	if !t.Run("incompatible_candidate", func(t *testing.T) {
		candidate := startTakeoverChild(t, s, s.StateDir)
		w := httptest.NewRecorder()
		candidate.ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
		if w.Code != http.StatusServiceUnavailable {
			t.Fatal("candidate became ready on 005", w.Body.String())
		}
		replayCall(t, candidate, "scenarios", "", map[string]any{}, 404, nil)
		replayCall(t, candidate, "runs", "test:blocked", map[string]any{}, 404, nil)
	}) {
		return
	}
	checkPreviousBatch(t, db)
	_, err = db.Exec(`ALTER TABLE artifacts_uploaded_samples RENAME TO fixture_conflict;
 INSERT INTO artifacts (artifact_id,file_id,version,kind,schema_version,body_key,sha256,size_bytes,
 published_at,expires_at,retained,availability,upload_key,request_digest)
 VALUES ('prior','file',1,'http-capture','v1',repeat('a',32),encode(sha256('prior'::bytea),'hex'),5,
 now(),now()+interval '1 day',true,'available','prior-upload',repeat('b',64))`)
	if err != nil {
		t.Fatal(err)
	}
	if err := initialize(); err == nil {
		t.Fatal("populated upgrade without backup destination")
	}
	root := t.TempDir()
	t.Setenv("PROVING_GROUND_BACKUP_ROOT", root)
	objects := filepath.Join(s.ArtifactRoot, "objects")
	if err := os.MkdirAll(objects, 0700); err != nil {
		t.Fatal(err)
	}
	if err := initialize(); !errors.Is(err, artifact.ErrBodyMissing) {
		t.Fatalf("missing original body: %v", err)
	}
	checkPreviousBatch(t, db)
	if err := os.WriteFile(filepath.Join(objects, strings.Repeat("a", 32)+".body"), []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	interruptMigrationDump(t, db, s.StateDir)
	checkPreviousBatch(t, db)
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatal("failed backup left a point", err)
	}
	if err := initialize(); err != nil {
		t.Fatal(err)
	}
	if err := persistence.CheckDeployment(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := initialize(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatal("expected one verified backup before migration", err)
	}
	dir := filepath.Join(root, entries[0].Name())
	raw, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	m, err := verifyPoint(t.Context(), dir, digest, entries[0].Name())
	if err != nil || len(m.Versions) != 1 || m.Versions[0].File.ID != "file" || m.Versions[0].Omitted != "" {
		t.Fatal("incomplete previous batch backup", err)
	}
	recovered := restoreTestPoint(t, target, dir, m, digest)
	restored, err := pgx.ParseConfig(recovered.URL)
	if err != nil {
		t.Fatal("invalid restore connection")
	}
	previous := stdlib.OpenDB(*restored)
	defer previous.Close()
	checkPreviousBatch(t, previous)
	if err := persistence.CheckRestoredIndex(t.Context(), previous, m.BackupSnapshot); err != nil {
		t.Fatal(err)
	}
	if state, err := store.Read(); err != nil || state.Intake != "paused" {
		t.Fatal(state, err)
	}
}

func checkPreviousBatch(t *testing.T, db *sql.DB) {
	t.Helper()
	var previous bool
	err := db.QueryRow(`SELECT count(*)=5 AND max(version)=5 AND NOT EXISTS (
 SELECT 1 FROM pg_attribute WHERE attrelid='artifacts'::regclass AND attname='upload_project_id' AND NOT attisdropped)
 FROM platform_schema_migrations`).Scan(&previous)
	if err != nil || !previous {
		t.Fatal("expected unmodified batch 005", err)
	}
}

func interruptMigrationDump(t *testing.T, db *sql.DB, root string) {
	t.Helper()
	tx := blockDump(t, db)
	defer tx.Rollback()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { defer close(done); done <- run(ctx, 0, root, true) }()
	defer func() { cancel(); <-done }()
	waitForDump(t, db, done)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("expected cancelled pre-migration dump", err)
	}
}
