package main

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Lose the exporter only after the real pg_dump has imported its snapshot.
// Close only this test's dedicated connection, never another backend by PID.
func breakBackupExporter(t *testing.T, s config.DatabaseSettings, db *sql.DB, parent string) {
	t.Helper()
	cfg, err := pgx.ParseConfig(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	socket := make(chan net.Conn, 1)
	prior := stdlib.OpenDB(*cfg, stdlib.OptionAfterConnect(func(ctx context.Context, c *pgx.Conn) error {
		select {
		case socket <- c.PgConn().Conn():
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}))
	defer prior.Close()
	tx := blockDump(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	done := make(chan error, 1)
	go func() {
		defer close(done)
		_, _, err := stoppedPoint(ctx, s, parent, prior)
		done <- err
	}()
	defer func() {
		cancel()
		_ = tx.Rollback()
		for range done {
		}
	}()
	waitForDump(t, db, done)
	select {
	case conn := <-socket:
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "confirm database snapshot") {
		t.Fatalf("lost exporter must fail at snapshot confirmation: %v", err)
	}
}

func TestBackupInterruptedPoint(t *testing.T) {
	destination := os.Getenv("PG_V3_RESTORE_TEST_DATABASE_URL")
	if destination == "" {
		t.Skip("requires a disposable second PostgreSQL database")
	}
	s := config.DatabaseSettings{URL: replayDatabase(t), StateDir: testDeployment(t), Generation: "test", ArtifactRoot: t.TempDir()}
	if !t.Run("initialize", func(t *testing.T) { replayService(t, s) }) {
		return
	}
	if _, err := (instance.IntakeStore{Root: s.StateDir, Generation: s.Generation}).Update("pause"); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	local, err := artifact.OpenLocalStore(s.ArtifactRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	pub, err := artifact.NewPublisher(local, persistence.ArtifactIndex{DB: db})
	if err != nil {
		t.Fatal(err)
	}
	spec := artifact.PublicationSpec{ProjectID: "shop", Kind: contract.Ref{ID: "http-capture", Version: "v1"}}
	publish := func(text string) artifact.Record {
		t.Helper()
		spec.Identity.UploadKey = text
		rec, err := pub.Publish(t.Context(), spec, strings.NewReader(text), 100)
		if err != nil {
			t.Fatal(err)
		}
		spec.FileID = rec.Ref.ID
		return rec
	}
	parent := t.TempDir()
	publish("first")
	old, digest, err := maintenanceBackup(t.Context(), s, parent)
	if err != nil {
		t.Fatal(err)
	}
	checkOld := func() {
		t.Helper()
		entries, err := os.ReadDir(parent)
		if err != nil || len(entries) != 1 || entries[0].Name() != old.Point {
			t.Fatalf("interrupted backup changed published points: %v %v", entries, err)
		}
		if _, err := verifyPoint(t.Context(), filepath.Join(parent, old.Point), digest, old.Point); err != nil {
			t.Fatal(err)
		}
	}
	second := publish("second")
	breakBackupExporter(t, s, db, parent)
	checkOld()

	// Version one has already been copied when the next body ends early.
	path := filepath.Join(s.ArtifactRoot, "objects", second.Body.Key+".body")
	if err := os.Truncate(path, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := maintenanceBackup(t.Context(), s, parent); !errors.Is(err, artifact.ErrIntegrity) || !strings.Contains(err.Error(), second.Ref.ID+"/"+second.Ref.Version) {
		t.Fatalf("short copy must identify the failed version: %v", err)
	}
	checkOld()
	if err := os.WriteFile(path, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	latest := publish("third")
	next, sum, err := maintenanceBackup(t.Context(), s, parent)
	if err != nil {
		t.Fatal(err)
	}
	if next.Point == old.Point || len(next.Versions) != 3 || next.Versions[2].File != latest.Ref {
		t.Fatal("retry did not use a fresh snapshot")
	}
	verifyRestoredBackup(t, destination, parent, next, sum)
	if _, err := verifyPoint(t.Context(), filepath.Join(parent, old.Point), digest, old.Point); err != nil {
		t.Fatal(err)
	}
}

func verifyRestoredBackup(t *testing.T, destination, parent string, next backupManifest, sum string) {
	t.Helper()
	dir := filepath.Join(parent, next.Point)
	restored := restoreTestPoint(t, destination, dir, next, sum)
	target, err := pgx.ParseConfig(restored.URL)
	if err != nil {
		t.Fatal(err)
	}
	copyDB := stdlib.OpenDB(*target)
	defer copyDB.Close()
	if err := persistence.CheckRestoredIndex(t.Context(), copyDB, next.BackupSnapshot); err != nil {
		t.Fatal(err)
	}
}
