package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// The second database is disposable. Never use --clean or replace an existing schema.
func TestMaintenanceBackup(t *testing.T) {
	destination := os.Getenv("PG_V3_RESTORE_TEST_DATABASE_URL")
	reader := os.Getenv("PG_V3_RESTORE_READER_URL")
	if destination == "" || reader == "" {
		t.Skip("requires a disposable restore database, its read-only role and pg_dump/pg_restore")
	}
	upstream := &delayedTask{terminalStatus: "cancelled"}
	settings := remoteTestSettings(t, upstream)
	parent := t.TempDir()
	var run string
	var stream struct {
		Version string `json:"event_stream_version"`
	}
	var report persistence.ReportView
	var sample artifact.Record
	if !t.Run("source", func(t *testing.T) {
		h, db := replayService(t, settings)
		run = launchRemoteTimeout(t, h)
		waitForCleanupPending(t, h, run, "cancelled")
		upstream.confirmed.Store(true)
		verifyTimeoutReport(t, h, run, "cancelled")
		replayCall(t, h, run, "", nil, 200, &stream)
		replayCall(t, h, run+"/report", "", nil, 200, &report)
		sample = addBackupFixture(t, settings, db, strings.TrimPrefix(run, "runs/"))
	}) {
		return
	}
	if _, _, err := maintenanceBackup(t.Context(), settings, parent); err == nil {
		t.Fatal("backup accepted open intake")
	}
	intake := instance.IntakeStore{Root: settings.StateDir, Generation: settings.Generation}
	if _, err := intake.Update("pause"); err != nil {
		t.Fatal(err)
	}
	lock, err := instance.TryLock(settings.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = maintenanceBackup(t.Context(), settings, parent)
	lock.Close()
	if !errors.Is(err, instance.ErrAlreadyHeld) {
		t.Fatalf("backup ran without exclusive lock: %v", err)
	}
	addUnfinishedRecoveryWork(t, settings.URL)
	m, digest, err := maintenanceBackup(t.Context(), settings, parent)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, m.Point)
	if len(m.Versions) != 2 || m.Versions[0].File != sample.Ref || !m.Versions[0].Retained || m.Versions[0].Omitted != "" || m.Versions[1].Omitted != "expired" {
		t.Fatalf("unexpected backup scope: %+v", m.Versions)
	}
	sourceBody := filepath.Join(settings.ArtifactRoot, "objects", sample.Body.Key+".body")
	if err := os.Remove(sourceBody); err != nil {
		t.Fatal(err)
	}
	if _, _, err := maintenanceBackup(t.Context(), settings, parent); !errors.Is(err, artifact.ErrBodyMissing) {
		t.Fatalf("missing source: %v", err)
	}
	if list, err := os.ReadDir(parent); err != nil || len(list) != 1 || list[0].Name() != m.Point {
		t.Fatal("failed point published or last backup changed", err)
	}
	if _, err := verifyPoint(t.Context(), dir, digest, m.Point); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyPoint(t.Context(), dir, digest, "other"); err == nil {
		t.Fatal("wrong point accepted")
	}
	if _, err := verifyPoint(t.Context(), dir, strings.Repeat("0", 64), m.Point); err == nil {
		t.Fatal("wrong digest accepted")
	}
	alterDump(t, dir, digest, m)
	restored := restoreTestPoint(t, destination, dir, m, digest)
	restored.ReadOnlyArtifactRoot = mountVerificationPoint(t, dir)
	adminURL := restored.URL
	t.Run("owner", func(t *testing.T) { rejectRestoreService(t, restored) })
	u, e := url.Parse(reader)
	if e != nil {
		t.Fatal("invalid read-only verification URL")
	}
	q := u.Query()
	q.Set("search_path", m.Schema)
	u.RawQuery = q.Encode()
	restored.URL = u.String()
	t.Run("source_connection", func(t *testing.T) {
		bad := restored
		bad.URL = settings.URL
		rejectRestoreService(t, bad)
	})
	wrong := restored
	wrong.RestoredManifestSHA256 = strings.Repeat("0", 64)
	invalid, wrongDB, err := configureService(t.Context(), wrong, false)
	if wrongDB != nil {
		wrongDB.Close()
	}
	if invalid != nil || err == nil {
		t.Fatal("restored service accepted wrong manifest digest")
	}
	h, db, err := configureService(t.Context(), restored, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer h.(*serviceWithShutdown).Shutdown()
	var ro bool
	if err = db.QueryRow("SELECT current_setting('transaction_read_only')::boolean").Scan(&ro); err != nil || !ro {
		t.Fatal("restored connection is writable", err)
	}
	var writable bool
	if err = db.QueryRow("SELECT has_table_privilege('runs','INSERT,UPDATE,DELETE')").Scan(&writable); err != nil || writable {
		t.Fatal("verification role can edit Runs", err)
	}
	t.Run("identity", func(t *testing.T) { checkRestoreIdentity(t, db, m) })
	t.Run("privilege_drift", func(t *testing.T) {
		checkRestorePrivilegeDrift(t, h, restored, adminURL, m.Schema)
	})
	ready := httptest.NewRecorder()
	h.ServeHTTP(ready, httptest.NewRequest("GET", "/readyz", nil))
	var status struct {
		Status    string
		Mode      string
		Point     string `json:"point_id"`
		Accepting bool   `json:"accepting_runs"`
	}
	if ready.Code != 200 || json.Unmarshal(ready.Body.Bytes(), &status) != nil || status.Point != m.Point || status.Status != "isolated_ready" || status.Mode != "read_only" || status.Accepting {
		t.Fatal(ready.Body.String())
	}
	replayCall(t, h, run+"/events?after_seq=0&event_stream_version="+stream.Version, "", nil, 409, nil)
	verifyTimeoutReport(t, h, run, "cancelled")
	var planID string
	if err = db.QueryRow("SELECT plan_id FROM runs WHERE run_id=$1", strings.TrimPrefix(run, "runs/")).Scan(&planID); err != nil {
		t.Fatal(err)
	}
	checkIsolatedWrites(t, h, planID, run)
	replayCall(t, h, "scenarios", "", map[string]any{}, 503, nil)
	if target := os.Getenv("PG_V3_SCENARIO_TEST_DATABASE_URL"); target != "" {
		t.Run("scenario_copy", func(t *testing.T) {
			verifyScenarioCopy(t, target, dir, m, digest, h, run, planID, stream.Version)
		})
	}
	if err := persistence.CheckRestoredIndex(t.Context(), db, m.BackupSnapshot); err != nil {
		t.Fatal(err)
	}
	verifyBackupDownloads(t, h, run, dir, sample, m, digest)
	checkUnfinishedRecoveryWork(t, db)
	var saved persistence.ReportView
	replayCall(t, h, run+"/report?version="+report.Version, "", nil, 200, &saved)
	if saved.ID == "" || saved.ID != report.ID || string(saved.Body) != string(report.Body) {
		t.Fatal("report changed after restore")
	}
	if upstream.started.Load() != 1 || upstream.stops.Load() != 1 {
		t.Fatal("restore contacted execution service")
	}
}

func addBackupFixture(t *testing.T, s config.DatabaseSettings, db *sql.DB, run string) artifact.Record {
	t.Helper()
	store, err := artifact.OpenLocalStore(s.ArtifactRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	idx := persistence.ArtifactIndex{DB: db}
	pub, err := artifact.NewPublisher(store, idx)
	if err != nil {
		t.Fatal(err)
	}
	spec := artifact.PublicationSpec{ProjectID: "shop", Identity: artifact.PublicationIdentity{UploadKey: "first"}, Kind: contract.Ref{ID: "http-capture", Version: "v1"}}
	sample, err := pub.Publish(t.Context(), spec, strings.NewReader("sample"), 100)
	if err != nil {
		t.Fatal(err)
	}
	if err = idx.Retain(t.Context(), sample.Ref); err != nil {
		t.Fatal(err)
	}
	spec.FileID = sample.Ref.ID
	spec.Identity.UploadKey = "second"
	expired, err := pub.Publish(t.Context(), spec, strings.NewReader("expired"), 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE artifacts SET availability='expired' WHERE body_key=$1", expired.Body.Key); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO evidence(evidence_id,run_id,artifact_id,source_ref,observed_at)
 SELECT 'fixture-'||version,$1,artifact_id,'{}',now() FROM artifacts WHERE file_id=$2`, run, sample.Ref.ID)
	if err != nil {
		t.Fatal(err)
	}
	recordFixtureUses(t, db, run, sample.Ref.ID)
	return sample
}

func restoreTestPoint(t *testing.T, destination, dir string, m backupManifest, digest string) config.DatabaseSettings {
	t.Helper()
	cfg, err := pgx.ParseConfig(destination)
	if err != nil || cfg.Database == m.Database {
		t.Fatal("use an independent restore database")
	}
	env, err := dumpEnvironment(destination, cfg)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "pg_restore", "--no-password", "--single-transaction", "--no-owner", "--no-privileges", "--dbname", cfg.Database, filepath.Join(dir, "database.dump"))
	cmd.Env = env
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restore failed: %v %.250s", err, data)
	}
	u, err := url.Parse(destination)
	if err != nil {
		t.Fatal("invalid restore URL")
	}
	q := u.Query()
	q.Set("search_path", m.Schema)
	u.RawQuery = q.Encode()
	return config.DatabaseSettings{ReadOnly: true, ReadOnlyArtifactRoot: dir, RestoredManifestSHA256: digest, URL: u.String(), Generation: m.Generation, StateDir: t.TempDir()}
}

func verifyBackupDownloads(t *testing.T, h http.Handler, run, dir string, sample artifact.Record, m backupManifest, digest string) {
	t.Helper()
	path := run + "/evidence/fixture-1"
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest("GET", "/api/v3/"+path+"/content", nil))
	if get.Code != 200 || get.Body.String() != "sample" {
		t.Fatal(get.Code, get.Body.String())
	}
	replayCall(t, h, run+"/evidence/fixture-2/content", "", nil, 410, nil)
	body := filepath.Join(dir, "objects", sample.Body.Key+".body")
	if err := os.WriteFile(body, []byte("alter!"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"artifact_body_corrupt", "artifact_body_missing"} {
		if code == "artifact_body_missing" {
			if err := os.Remove(body); err != nil {
				t.Fatal(err)
			}
		}
		var problem struct{ Code string }
		replayCall(t, h, path+"/content", "", nil, 409, &problem)
		if problem.Code != code {
			t.Fatal(problem)
		}
		replayCall(t, h, path, "", nil, 200, nil)
		if _, err := verifyPoint(t.Context(), dir, digest, m.Point); err == nil {
			t.Fatal("damaged point verified")
		}
	}
}

func TestBackupSnapshotExcludesLaterVersion(t *testing.T) {
	destination := os.Getenv("PG_V3_RESTORE_TEST_DATABASE_URL")
	if destination == "" {
		t.Skip("requires a disposable second PostgreSQL database")
	}
	s := config.DatabaseSettings{URL: replayDatabase(t), StateDir: testDeployment(t), Generation: "test", ArtifactRoot: t.TempDir()}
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
	spec := artifact.PublicationSpec{ProjectID: "shop", Identity: artifact.PublicationIdentity{UploadKey: "old"}, Kind: contract.Ref{ID: "http-capture", Version: "v1"}}
	first, err := pub.Publish(t.Context(), spec, strings.NewReader("old"), 10)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	env, err := dumpEnvironment(s.URL, cfg)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	snapshot, err := persistence.ExportBackup(t.Context(), db, nil, func(ctx context.Context, id, schema string) error {
		spec.FileID = first.Ref.ID
		spec.Identity.UploadKey = "new"
		if _, err := pub.Publish(ctx, spec, strings.NewReader("new"), 10); err != nil {
			return err
		}
		_, err := dumpDatabase(ctx, env, id, schema, filepath.Join(dir, "database.dump"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Versions) != 1 || snapshot.Versions[0].File != first.Ref {
		t.Fatal("unstable snapshot scope")
	}
	// Keep the later-version check independent of the source identity guard.
	other := snapshot
	other.Database += "_another"
	if persistence.CheckRestoredIndex(t.Context(), db, other) == nil {
		t.Fatal("accepted a later version in the live index")
	}
	restored := restoreTestPoint(t, destination, dir, backupManifest{BackupSnapshot: snapshot}, "")
	target, err := pgx.ParseConfig(restored.URL)
	if err != nil {
		t.Fatal(err)
	}
	copyDB := stdlib.OpenDB(*target)
	defer copyDB.Close()
	if err := persistence.CheckRestoredIndex(t.Context(), copyDB, snapshot); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = persistence.ExportBackup(ctx, db, nil, func(context.Context, string, string) error { cancel(); return nil })
	if err == nil {
		t.Fatal("export succeeded after the shared snapshot was cancelled")
	}
}

func alterDump(t *testing.T, dir, digest string, m backupManifest) {
	t.Helper()
	path := filepath.Join(dir, "database.dump")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("extra"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyPoint(t.Context(), dir, digest, m.Point); err == nil {
		t.Fatal("modified dump verified")
	}
	if err = os.Truncate(path, m.Dump.SizeBytes); err != nil {
		t.Fatal(err)
	}
	if _, err = verifyPoint(t.Context(), dir, digest, m.Point); err != nil {
		t.Fatal(err)
	}
}
