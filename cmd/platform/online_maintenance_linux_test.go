package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

// Pause the real pg_dump after the protected manifest was captured. The
// exporter's own queries never read baselines, so only the dump waits.
func blockDump(t *testing.T, db *sql.DB) *sql.Tx {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	if _, err = tx.ExecContext(t.Context(), "LOCK TABLE baselines IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	return tx
}

func waitForDump(t *testing.T, db *sql.DB, done <-chan error) {
	t.Helper()
	waitForTableLock(t, db, done, "baselines")
}

func waitForTableLock(t *testing.T, db *sql.DB, done <-chan error, table string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE database=(SELECT oid FROM pg_database WHERE datname=current_database()) AND relation=$1::text::regclass AND NOT granted)`, table).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("command exited before waiting on %s: %v", table, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
}

func TestOnlineBackupCleanup(t *testing.T) {
	s := harnessTestSettings(t, http.NotFoundHandler())
	s.BackupRoot = t.TempDir()
	h, db := replayService(t, s)
	request := func(ctx context.Context, task string, out io.Writer) error {
		limited, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		return requestMaintenance(limited, s.StateDir, task, 20*time.Second, out)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/backup", nil))
	if w.Code != 404 {
		t.Fatalf("public backup endpoint: %d", w.Code)
	}
	local, err := artifact.OpenLocalStore(s.ArtifactRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	index := persistence.ArtifactIndex{DB: db}
	pub, err := artifact.NewPublisher(local, index)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(key, id string) artifact.Record {
		t.Helper()
		spec := artifact.PublicationSpec{FileID: id, ProjectID: "shop", Identity: artifact.PublicationIdentity{UploadKey: key}, Kind: contract.Ref{ID: "http-capture", Version: "v1"}}
		rec, err := pub.Publish(t.Context(), spec, strings.NewReader(key), 100)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	old := publish("old", "")
	tx := blockDump(t, db)
	var receipt bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- request(t.Context(), "backup", &receipt) }()
	waitForDump(t, db, done)
	if err := request(t.Context(), "backup", io.Discard); err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("overlapping backup: %v", err)
	}
	later := publish("later", old.Ref.ID)
	if _, err = db.Exec("UPDATE artifacts SET expires_at=now()-interval '1 minute' WHERE file_id=$1", old.Ref.ID); err != nil {
		t.Fatal(err)
	}
	cleanup := func(want cleanupReport) {
		t.Helper()
		var out bytes.Buffer
		if err := request(t.Context(), "cleanup", &out); err != nil {
			t.Fatal(err)
		}
		var got cleanupReport
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || got != want {
			t.Fatalf("cleanup got %v, want %v: %v", got, want, err)
		}
	}
	cleanup(cleanupReport{Expired: 1, Deferred: 1, Complete: true})
	if _, err = local.OpenVerified(t.Context(), later.Body); !errors.Is(err, artifact.ErrBodyMissing) {
		t.Fatal("later version still present", err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	var result struct {
		Directory string
		Point     string `json:"point_id"`
		Digest    string `json:"manifest_sha256"`
	}
	if err = json.Unmarshal(receipt.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	cleanup(cleanupReport{Expired: 1, Complete: true})
	m, err := verifyPoint(t.Context(), result.Directory, result.Digest, result.Point)
	if err != nil || len(m.Versions) != 1 || m.Versions[0].File != old.Ref || m.Versions[0].Omitted != "" {
		t.Fatal("snapshot changed", err)
	}
	var runs int
	if err = db.QueryRow("SELECT count(*) FROM runs").Scan(&runs); err != nil || runs != 0 {
		t.Fatal("maintenance created Runs", err)
	}
	// Disconnect during the next export. Wait for the controller to drop the
	// private stage before allowing a new sweep to claim the protected file.
	cancelFile := publish("interrupt", "")
	next := blockDump(t, db)
	client, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { done <- request(client, "backup", io.Discard) }()
	waitForDump(t, db, done)
	cancel()
	if err = <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation: %v", err)
	}
	waitForOnlyPoint(t, s.BackupRoot, result.Point)
	if err = next.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE artifacts SET expires_at=now()-interval '1 minute' WHERE file_id=$1", cancelFile.Ref.ID); err != nil {
		t.Fatal(err)
	}
	cleanup(cleanupReport{Expired: 1, Complete: true})
}

func waitForOnlyPoint(t *testing.T, parent, point string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		entries, err := os.ReadDir(parent)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 1 && entries[0].Name() == filepath.Base(point) {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("incomplete stage or unexpected point: %v", entries)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestOnlineBackupShutdown(t *testing.T) {
	s := harnessTestSettings(t, http.NotFoundHandler())
	s.BackupRoot = t.TempDir()
	_, initDB, err := configureService(t.Context(), s, true)
	if initDB != nil {
		initDB.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	h, db, err := configureService(ctx, s, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	shutdown := sync.OnceFunc(h.(*serviceWithShutdown).Shutdown)
	defer shutdown()
	tx := blockDump(t, db)
	defer tx.Rollback()
	done := make(chan error, 1)
	go func() { done <- requestMaintenance(t.Context(), s.StateDir, "backup", 30*time.Second, io.Discard) }()
	waitForDump(t, db, done)
	stop()
	shutdown()
	if err := <-done; err == nil {
		t.Fatal("shutdown acknowledged a blocked backup")
	}
	if entries, err := os.ReadDir(s.BackupRoot); err != nil || len(entries) != 0 {
		t.Fatal("shutdown left staged data", entries, err)
	}
	if _, err := os.Stat(maintenancePath(s.StateDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("socket still present after shutdown", err)
	}
}

func TestOnlineCleanupResumesPending(t *testing.T) {
	s := harnessTestSettings(t, http.NotFoundHandler())
	s.BackupRoot = t.TempDir()
	_, db := replayService(t, s)
	local, err := artifact.OpenLocalStore(s.ArtifactRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	index := persistence.ArtifactIndex{DB: db}
	pub, err := artifact.NewPublisher(local, index)
	if err != nil {
		t.Fatal(err)
	}
	spec := artifact.PublicationSpec{ProjectID: "shop", Identity: artifact.PublicationIdentity{UploadKey: "original"}, Kind: contract.Ref{ID: "http-capture", Version: "v1"}}
	rec, err := pub.Publish(t.Context(), spec, strings.NewReader("original"), 100)
	if err != nil {
		t.Fatal(err)
	}
	if err = index.BeginCleanup(t.Context(), rec.Ref); err != nil {
		t.Fatal(err)
	}
	// The previous process exited between unlink and its final database write.
	if err = os.Remove(filepath.Join(s.ArtifactRoot, "objects", rec.Body.Key+".body")); err != nil {
		t.Fatal(err)
	}
	receipt := bytes.Buffer{}
	if err = requestMaintenance(t.Context(), s.StateDir, "backup", 10*time.Second, &receipt); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Directory string
		Digest    string `json:"manifest_sha256"`
	}
	if err = json.Unmarshal(receipt.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	m, err := readManifest(t.Context(), result.Directory, result.Digest)
	if err != nil || len(m.Versions) != 1 || m.Versions[0].Omitted != "cleanup_pending" {
		t.Fatal("omitted pending cleanup", err)
	}
	if err = requestMaintenance(t.Context(), s.StateDir, "cleanup", 10*time.Second, io.Discard); err != nil {
		t.Fatal(err)
	}
	item, err := index.FindLifecycle(t.Context(), rec.Ref)
	if err != nil || item.State != artifact.Expired {
		t.Fatalf("pending cleanup not resumed: %v %v", item.State, err)
	}
}

// Deleting a page changes the candidate set. Pagination must not skip the
// next version or claim the explicitly retained version.
func TestOnlineCleanupPagination(t *testing.T) {
	s := harnessTestSettings(t, http.NotFoundHandler())
	s.BackupRoot = t.TempDir()
	_, db := replayService(t, s)
	_, err := db.Exec(`
 INSERT INTO artifacts(artifact_id,file_id,version,kind,schema_version,body_key,sha256,size_bytes,published_at,expires_at,retained,availability,upload_key,request_digest,upload_project_id)
 SELECT 'old-'||v,'shared',v,'http-capture','v1',lpad(to_hex(v),32,'0'),repeat('a',64),1,now()-interval '15 days',now()-interval '1 day',
 v=130,CASE WHEN v=130 THEN 'available' ELSE 'cleanup_pending' END,'old-'||v,repeat('b',64),'shop' FROM generate_series(1,130) v`)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err = requestMaintenance(t.Context(), s.StateDir, "cleanup", 20*time.Second, &buf); err != nil {
		t.Fatal(err)
	}
	var report cleanupReport
	if err = json.Unmarshal(buf.Bytes(), &report); err != nil || report != (cleanupReport{Expired: 129, Complete: true}) {
		t.Fatal(buf.String(), err)
	}
	var retained bool
	if err = db.QueryRow("SELECT retained AND availability='available' FROM artifacts WHERE version=130").Scan(&retained); err != nil || !retained {
		t.Fatal("retained file modified", err)
	}
}
