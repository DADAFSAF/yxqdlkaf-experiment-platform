package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
)

func TestFirstDeployment(t *testing.T) {
	t.Run("immediate", func(t *testing.T) { testFirstDeployment(t, false) })
	t.Run("executor-added", func(t *testing.T) { testFirstDeployment(t, true) })
}

func testFirstDeployment(t *testing.T, deferred bool) {
	settings := admissionTaskSettings(t, new(admissionCalls))
	settings.StateDir = t.TempDir()
	store := instance.IntakeStore{Root: settings.StateDir, Generation: settings.Generation}
	db, err := openDeploymentDatabase(t.Context(), settings, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	installStartupSQL(t, db)
	wrong := settings
	wrong.Generation = "other"
	_, stop := startDeploymentHandler(t, wrong, 503)
	stop()
	if deferred {
		setupSite(t, settings)
		basic := siteBinding(t, settings, true)

		basic.ArtifactRoot = ""
		h, stop := startDeploymentHandler(t, basic, 200)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v3/runs", nil))
		stop()
		if w.Code != 503 {
			t.Fatal("unconfigured runtime admitted a run")
		}
		state, err := store.Read()
		if err != nil || !state.AwaitingExecutor || state.Intake != "paused" {
			t.Fatal(state, err)
		}
	}
	exerciseStartupRuns(t, settings, deferred, store)
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM runs").Scan(&count); err != nil || count != 2 {
		t.Fatal("unexpected run count", count, err)
	}
	t.Log("stored runs=2")
	if paused, err := store.Paused(); err != nil || !paused {
		t.Fatal("manual pause lost", err)
	}
	if err := os.WriteFile(filepath.Join(settings.StateDir, "deployment", "intake.json"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	_, stop = startDeploymentHandler(t, settings, 503)
	stop()
	if _, err := store.Read(); err == nil {
		t.Fatal("damaged state was silently replaced")
	}
	lost := settings
	lost.StateDir = t.TempDir()
	_, stop = startDeploymentHandler(t, lost, 503)
	stop()
}

func installStartupSQL(t *testing.T, db *sql.DB) {
	t.Helper()
	read := func(file string) string {
		t.Helper()
		b, err := os.ReadFile("../../sql/" + file)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\\set ON_ERROR_STOP on", "")
	}
	install := strings.Replace(read("install.sql"), "\\ir verify.sql", read("verify.sql"), 1)
	install = strings.Replace(install, ":'generation'", "'test'", 1)
	if _, err := db.ExecContext(t.Context(), install); err != nil {
		t.Fatal(err)
	}
}

func startDeploymentHandler(t *testing.T, s config.DatabaseSettings, want int) (http.Handler, func()) {
	t.Helper()

	h, pool, err := configureService(t.Context(), s, false)
	if err != nil {
		if pool != nil {
			pool.Close()
		}
		t.Fatal(err)
	}
	stop := func() {
		if live, ok := h.(interface{ Shutdown() }); ok {
			live.Shutdown()
		}
		pool.Close()
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if want == 200 {
		assertStartupReads(t, h, w)
	}
	if w.Code != want {
		stop()
		t.Fatalf("readyz %d: %s", w.Code, w.Body)
	}
	return h, stop
}

func exerciseStartupRuns(t *testing.T, settings config.DatabaseSettings, deferred bool, store instance.IntakeStore) {
	t.Helper()
	// Reuse the same frozen plan but never the same submission key. Otherwise
	// replaying the old receipt could mask a service that cannot admit new work.
	var planBody map[string]string
	var generation, firstID string
	submit := func(key string, want int) {
		t.Helper()
		current := settings
		if deferred {
			current = siteBinding(t, settings, key == "query-only")
		}
		h, stop := startDeploymentHandler(t, current, 200)
		defer stop()
		if planBody == nil {
			plan := freezeAdmissionTask(t, h)
			generation = plan.Generation
			planBody = map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
		}
		var run struct {
			ID   string `json:"run_id"`
			Code string `json:"code"`
		}
		replayCall(t, h, "runs", generation+":"+key, planBody, want, &run)
		if want == http.StatusServiceUnavailable {
			expected := "run_intake_paused"
			if key == "query-only" {
				expected = "run_execution_unconfigured"
			}
			t.Logf("%s POST runs 503 code=%s", key, run.Code)
			if run.ID != "" || run.Code != expected {
				t.Fatalf("unexpected pause response: %+v", run)
			}
			return
		}
		if run.ID == "" || run.ID == firstID {
			t.Fatal("expected a new run")
		}
		replayCall(t, h, "runs/"+run.ID, "", nil, 200, nil)
		awaitReplay(t, h, run.ID)
		t.Logf("POST runs 202 run_id=%s, GET run and report 200", run.ID)
		firstID = run.ID
	}
	submit("first", http.StatusAccepted)
	submit("restart", http.StatusAccepted)
	if _, err := store.Update("pause"); err != nil {
		t.Fatal(err)
	}
	submit("manual-pause", http.StatusServiceUnavailable)
	if deferred {
		checkFailedBinding(t, settings)
		submit("query-only", http.StatusServiceUnavailable)
		submit("pause-after-rollback", http.StatusServiceUnavailable)
	}
}

func assertStartupReads(t *testing.T, h http.Handler, ready *httptest.ResponseRecorder) {
	t.Helper()
	var body struct{ Status string }
	if ready.Code != 200 || ready.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(ready.Body.Bytes(), &body) != nil || body.Status != "ready" {
		t.Fatal("invalid readiness response")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Status != "ok" {
		t.Fatal("invalid health response")
	}
	replayCall(t, h, "runs", "", nil, 200, nil)
	t.Log("healthz=200 readyz=200 no-store GET runs=200")
}

func siteBinding(t *testing.T, s config.DatabaseSettings, queryOnly bool) config.DatabaseSettings {
	t.Helper()
	key := "PROVING_GROUND_PREVIEW_BINDINGS"
	t.Setenv(key, s.PreviewBindingsPath)
	if queryOnly {
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Database()
	if err != nil || cfg.Generation != s.Generation || cfg.URL != s.URL || cfg.PreviewBindingsPath == "" || (cfg.PreviewBindingsPath == s.PreviewBindingsPath) == queryOnly {
		t.Fatal("unexpected effective site settings", err)
	}
	cfg.StateDir = s.StateDir
	t.Logf("site binding query-only=%t override=%t", queryOnly, !queryOnly)
	return cfg
}

func checkFailedBinding(t *testing.T, s config.DatabaseSettings) {
	t.Helper()
	path := filepath.Join(s.StateDir, "deployment", "intake.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, bad := range []string{filepath.Join(dir, "missing"), dir} {
		t.Setenv("PROVING_GROUND_PREVIEW_BINDINGS", bad)
		cfg, err := config.Database()
		if err != nil {
			t.Fatal(err)
		}
		cfg.StateDir = s.StateDir
		_, pool, err := configureService(t.Context(), cfg, false)
		if pool != nil {
			pool.Close()
		}
		if err == nil {
			t.Fatal("invalid binding accepted")
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("changed intake on failed startup")
		}
	}
	t.Log("missing and non-regular bindings rejected; intake unchanged")
}
func setupSite(t *testing.T, s config.DatabaseSettings) {
	t.Helper()
	for _, key := range []string{"PROVING_GROUND_ARTIFACT_ROOT", "PROVING_GROUND_RECORDING_EXECUTION", "PROVING_GROUND_RECOVERY_GENERATION", "PROVING_GROUND_BACKUP_ROOT"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "application.yml")
	reg := config.Registration{Authority: "infra", ID: "local", Revision: "one"}
	preview := config.PreviewSettings{Location: reg, RecordingToolSHA256: strings.Repeat("a", 64),
		Targets: []config.HTTPTarget{{Registration: reg, ProjectID: "shop", URL: "http://127.0.0.1:9876"}}}
	body := fmt.Sprintf("preview_bindings: %q\nrecovery_generation: %q\nartifact_root: %q\n", replayConfig(t, preview), s.Generation, s.ArtifactRoot)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROVING_GROUND_CONFIG", path)
	t.Setenv("PROVING_GROUND_DATABASE_URL", s.URL)
}
