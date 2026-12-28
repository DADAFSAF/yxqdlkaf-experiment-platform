package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Opt in only in a private Linux mount namespace. The test process uses a
// separate writable path to simulate media damage after opening the volume.
func mountVerificationPoint(t *testing.T, dir string) string {
	t.Helper()
	if os.Getenv("PG_V3_TEST_READONLY_MOUNT") != "1" {
		return dir
	}
	target := t.TempDir()
	if err := syscall.Mount(dir, target, "", syscall.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Unmount(target, 0); err != nil {
			t.Error(err)
		}
	})
	if err := syscall.Mount("", target, "", syscall.MS_REMOUNT|syscall.MS_BIND|syscall.MS_RDONLY|syscall.MS_NOSUID|syscall.MS_NODEV, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "write-probe"), nil, 0600); !errors.Is(err, syscall.EROFS) {
		t.Fatal("expected read-only mount", err)
	}
	t.Log("read-only bind mount rejected writes with EROFS")
	return target
}

func checkIsolatedWrites(t *testing.T, h http.Handler, plan, run string) {
	t.Helper()
	var report struct{ Code string }
	replayCall(t, h, "runs/unscored/report", "", nil, 409, &report)
	if report.Code != "report_pending" {
		t.Fatal(report.Code)
	}
	var saved struct {
		Digest string `json:"digest"`
	}
	replayCall(t, h, "plans/"+plan, "", nil, 200, &saved)
	if saved.Digest == "" {
		t.Fatal("missing frozen plan digest")
	}
	replayCall(t, h, "runs", "test:write", map[string]string{"plan_id": plan, "plan_digest": saved.Digest}, 503, nil)
	for _, path := range []string{"plans", run + "/cancel", run + "/reconcile", run + "/reevaluate", "retrospectives"} {
		replayCall(t, h, path, "test:write", map[string]any{}, 503, nil)
	}
	replayCall(t, h, "samples?project_id=shop", "fixture-upload", []byte("forbidden"), 503, nil)
}

// Use a third disposable database and a pre-created restricted login. The
// fixture grants INSERT only on its newly restored scenario table.
func scenarioCopySettings(t *testing.T, target, dir string, m backupManifest, digest string) (config.DatabaseSettings, string) {
	t.Helper()
	writer := os.Getenv("PG_V3_SCENARIO_WRITER_URL")
	role, err := pgx.ParseConfig(writer)
	if writer == "" || err != nil || role.User == "" {
		t.Fatal("set PG_V3_SCENARIO_WRITER_URL to an isolated test login")
	}
	dst, err := pgx.ParseConfig(target)
	if err != nil || dst.Database != role.Database || dst.Database == m.Database {
		t.Fatal("use a separate database for the scenario writer")
	}
	copied := t.TempDir()
	if err := os.CopyFS(copied, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	s := restoreTestPoint(t, target, copied, m, digest)
	owner := stdlib.OpenDB(*dst)
	defer owner.Close()
	table := pgx.Identifier{m.Schema, "scenario_versions"}.Sanitize()
	if _, err := owner.ExecContext(t.Context(), "GRANT INSERT ON "+table+" TO "+pgx.Identifier{role.User}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(writer)
	if err != nil {
		t.Fatal("invalid verification connection")
	}
	q := u.Query()
	q.Set("search_path", m.Schema)
	u.RawQuery = q.Encode()
	t.Setenv("PROVING_GROUND_DATABASE_URL", u.String())
	t.Setenv("PROVING_GROUND_RECOVERY_GENERATION", m.Generation)
	t.Setenv("PROVING_GROUND_RESTORE_SCENARIO_TEST", "true")
	t.Setenv("PROVING_GROUND_READ_ONLY", "false")
	t.Setenv("PROVING_GROUND_RESTORED_ARTIFACT_ROOT", mountVerificationPoint(t, copied))
	t.Setenv("PROVING_GROUND_RESTORED_MANIFEST_SHA256", digest)
	t.Setenv("PROVING_GROUND_PREVIEW_BINDINGS", filepath.Join(t.TempDir(), "must-not-open"))
	t.Setenv("PROVING_GROUND_BACKUP_ROOT", t.TempDir())
	settings, err := config.Database()
	if err != nil {
		t.Fatal(err)
	}
	settings.StateDir = s.StateDir
	return settings, s.URL
}

// Only the history and scenario-copy routes are needed when the inspector's
// tool registrations do not match the version that created the backup.
func TestRestoreScenarioWithoutCatalog(t *testing.T) {
	target := os.Getenv("PG_V3_SCENARIO_TEST_DATABASE_URL")
	if target == "" || os.Getenv("PG_V3_SCENARIO_WRITER_URL") == "" {
		t.Skip("requires a disposable copy database and its restricted scenario writer")
	}
	s := config.DatabaseSettings{URL: replayDatabase(t), StateDir: t.TempDir(), Generation: "copy", ArtifactRoot: t.TempDir()}
	if _, err := (instance.IntakeStore{Root: s.StateDir, Generation: s.Generation}).Update("init"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(s.ArtifactRoot, "objects"), 0700); err != nil {
		t.Fatal(err)
	}
	_, source, err := configureService(t.Context(), s, true)
	if source != nil {
		defer source.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	ref := scenario.Ref{ID: "history", Version: "1"}
	initial, err := (persistence.Scenarios{DB: source}).Append(t.Context(), scenario.Definition{
		Ref: ref, ProjectID: "archived", Name: "historical configuration",
		Steps: []scenario.Step{{ID: "capture", Target: "local", Capability: scenario.Ref{ID: "traffic.http.record", Version: "v1"}}},
	}, "", "api")
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	point, sum, err := maintenanceBackup(t.Context(), s, parent)
	if err != nil {
		t.Fatal(err)
	}
	copySettings, _ := scenarioCopySettings(t, target, filepath.Join(parent, point.Point), point, sum)
	h, db, err := configureWithCatalog(t.Context(), copySettings, false, func() (*catalog.Catalog, error) {
		return nil, errors.New("unavailable inspector catalog")
	})
	if db != nil {
		defer db.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer h.(*serviceWithShutdown).Shutdown()
	ready := httptest.NewRecorder()
	h.ServeHTTP(ready, httptest.NewRequest("GET", "/readyz", nil))
	var status struct {
		Status, Mode string
		Point        string `json:"point_id"`
		Accepting    *bool  `json:"accepting_runs"`
	}
	if ready.Code != 200 || json.Unmarshal(ready.Body.Bytes(), &status) != nil || status.Point != point.Point ||
		status.Status != "isolated_ready" || status.Mode != "scenario_test" || status.Accepting == nil || *status.Accepting {
		t.Fatal(ready.Body.String())
	}
	var saved, duplicate scenario.Version
	replayCall(t, h, "scenarios/history/versions/1", "", nil, 200, &saved)
	if saved.Digest != initial.Digest {
		t.Fatal("historical digest changed")
	}
	draft := saved.Definition
	draft.Ref, draft.From = scenario.Ref{}, &ref
	replayCall(t, h, "scenarios", "", draft, 201, &duplicate)
	if !duplicate.Definition.Ref.Valid() || duplicate.Definition.Ref.ID == ref.ID || duplicate.Definition.From == nil || *duplicate.Definition.From != ref {
		t.Fatal("invalid copy identity")
	}
	replayCall(t, h, "plans", "", draft, 503, nil)
	replayCall(t, h, "runs", "copy:new", struct{}{}, 503, nil)
}

func verifyScenarioCopy(t *testing.T, target, dir string, m backupManifest, digest string, ro http.Handler, run, plan, originalStream string) {
	s, admin := scenarioCopySettings(t, target, dir, m, digest)
	wrong := s
	wrong.URL = admin
	rejectRestoreService(t, wrong)
	h, db, err := configureService(t.Context(), s, false)
	if db != nil {
		defer db.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer h.(*serviceWithShutdown).Shutdown()
	ready := httptest.NewRecorder()
	h.ServeHTTP(ready, httptest.NewRequest("GET", "/readyz", nil))
	var result struct {
		Mode      string
		Status    string
		Accepting bool   `json:"accepting_runs"`
		Point     string `json:"point_id"`
	}
	if ready.Code != 200 || json.Unmarshal(ready.Body.Bytes(), &result) != nil || result.Point != m.Point || result.Mode != "scenario_test" || result.Status != "isolated_ready" || result.Accepting {
		t.Fatal(ready.Body.String())
	}
	checkIsolatedWrites(t, h, plan, run)
	if _, err := os.Stat(maintenancePath(s.StateDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("maintenance listener", err)
	}
	if err := persistence.CheckRestoredIndex(t.Context(), db, m.BackupSnapshot); err != nil {
		t.Fatal(err)
	}
	checkRestoreStreams(t, h, ro, run, originalStream)
	checkScenarioChanges(t, h, ro, run, plan)
	checkUnfinishedRecoveryWork(t, db)
	var count int
	if err := db.QueryRow("SELECT count(*) FROM scenario_versions").Scan(&count); err != nil || count != 3 {
		t.Fatal(count, err)
	}
	if err := persistence.CheckDeployment(t.Context(), db); err == nil {
		t.Fatal("scenario marker missing")
	}
	if err := verifyRestoredRuns(admin); err == nil {
		t.Fatal("test changes accepted by deployment verification")
	}
	rejectRestoreService(t, s)
	official := config.DatabaseSettings{URL: admin, Generation: s.Generation, StateDir: testDeployment(t)}
	blocked, conn, err := configureService(t.Context(), official, false)
	if conn != nil {
		defer conn.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	blocked.ServeHTTP(response, httptest.NewRequest("GET", "/readyz", nil))
	replayCall(t, blocked, "scenarios", "", nil, 404, nil)
	if response.Code != 503 {
		t.Fatal("test copy promoted", response.Body.String())
	}
}

func rejectRestoreService(t *testing.T, s config.DatabaseSettings) {
	t.Helper()
	h, db, err := configureService(t.Context(), s, false)
	if db != nil {
		defer db.Close()
	}
	if svc, ok := h.(*serviceWithShutdown); ok {
		defer svc.Shutdown()
	}
	if err == nil || h != nil {
		t.Fatal("invalid recovery configuration started")
	}
}

func checkRestoreStreams(t *testing.T, edit, ro http.Handler, run, source string) {
	t.Helper()
	version := func(h http.Handler) string {
		var v struct {
			Stream string `json:"event_stream_version"`
		}
		replayCall(t, h, run, "", nil, 200, &v)
		if v.Stream == "" {
			t.Fatal("stream version missing")
		}
		return v.Stream
	}
	events := run + "/events?after_seq=0&event_stream_version="
	replayCall(t, edit, events+source, "", nil, 409, nil)
	replayCall(t, edit, events+version(ro), "", nil, 409, nil)
	replayCall(t, ro, events+version(edit), "", nil, 409, nil)
}

func checkScenarioChanges(t *testing.T, edit, ro http.Handler, run, plan string) {
	t.Helper()
	var p struct{ Scenario scenario.Ref }
	replayCall(t, edit, "plans/"+plan, "", nil, 200, &p)
	source := "scenarios/" + p.Scenario.ID + "/versions/" + p.Scenario.Version
	var initial, copyVersion, revision, again scenario.Version
	replayCall(t, edit, source, "", nil, 200, &initial)
	draft := initial.Definition
	draft.Ref = scenario.Ref{}
	replayCall(t, edit, "scenarios", "", draft, 422, nil)
	draft.From = &p.Scenario
	draft.FromRunID = strings.TrimPrefix(run, "runs/")
	draft.Name = "recovered copy"
	replayCall(t, edit, "scenarios", "", draft, 201, &copyVersion)
	ref := copyVersion.Definition.Ref
	if !ref.Valid() || ref.ID == p.Scenario.ID || copyVersion.Definition.From == nil || *copyVersion.Definition.From != p.Scenario {
		t.Fatal("copy lost lineage")
	}
	replayCall(t, ro, "scenarios/"+ref.ID+"/versions/"+ref.Version, "", nil, 404, nil)
	draft.From = nil
	draft.FromRunID = ""
	draft.Name = "revision"
	body := struct {
		Base string `json:"base_version"`
		scenario.Definition
	}{p.Scenario.Version, draft}
	path := "scenarios/" + p.Scenario.ID + "/versions"
	replayCall(t, edit, path, "", body, 201, &revision)
	if revision.BaseVersion != p.Scenario.Version || revision.Definition.Ref.ID != p.Scenario.ID || revision.Definition.Ref.Version == p.Scenario.Version {
		t.Fatal("revision changed base")
	}
	replayCall(t, edit, path, "", body, 409, nil)
	replayCall(t, ro, path, "", body, 503, nil)
	replayCall(t, edit, source, "", nil, 200, &again)
	if again.Digest != initial.Digest || again.Digest == "" {
		t.Fatal("original version changed")
	}
}

// Insert these after shutting down the source Runtime so its workers cannot
// consume the two pending jobs before the snapshot is established.
func addUnfinishedRecoveryWork(t *testing.T, dsn string) {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test database")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	_, err = db.ExecContext(t.Context(), `
 INSERT INTO runs (run_id,plan_id,status,accepted_at,run_deadline_at,artifact_retention_ms)
 SELECT 'unresolved',plan_id,'needs_review',accepted_at,run_deadline_at,artifact_retention_ms FROM runs;
 INSERT INTO runs (run_id,plan_id,status,accepted_at,run_deadline_at,artifact_retention_ms,finished_at,slot_released_at,cleanup)
 SELECT 'unscored',plan_id,status,accepted_at,run_deadline_at,artifact_retention_ms,finished_at,slot_released_at,cleanup FROM runs WHERE run_id <> 'unresolved';
 INSERT INTO run_events(run_id,seq,kind,occurred_at,observed_at,payload)
 SELECT 'unscored',1,'run_finished',finished_at,finished_at,jsonb_build_object('status',status,'evaluation_id','pending-initial')
 FROM runs WHERE run_id='unscored';
 UPDATE runs SET outcome_event_seq=1 WHERE run_id='unscored';
 INSERT INTO evaluations(evaluation_id,run_id,rule_version,state,initial,fixed_inputs,created_at)
 SELECT 'pending-initial','unscored',rule_version,'pending',true,fixed_inputs,now() FROM evaluations WHERE initial;`)
	if err != nil {
		t.Fatal(err)
	}
	checkUnfinishedRecoveryWork(t, db)
}

func checkUnfinishedRecoveryWork(t *testing.T, db *sql.DB) {
	t.Helper()
	pending, err := (persistence.Runs{DB: db}).RecoverySnapshot(t.Context())
	if err != nil || len(pending) != 1 || pending[0].RunID != "unresolved" {
		t.Fatal("unexpected recovery queue", len(pending), err)
	}
	jobs, err := (persistence.Evaluations{DB: db}).PendingEvaluations(t.Context(), 2)
	if err != nil || len(jobs) != 1 || jobs[0] != "pending-initial" {
		t.Fatal("unexpected evaluation queue", jobs, err)
	}
	var untouched bool
	if err := db.QueryRow(`SELECT r.status='needs_review' AND e.state='pending' AND e.recovery_attempts=0
 FROM runs r CROSS JOIN evaluations e WHERE r.run_id='unresolved' AND e.evaluation_id='pending-initial'`).Scan(&untouched); err != nil || !untouched {
		t.Fatal("isolation attempted background processing", err)
	}
}
