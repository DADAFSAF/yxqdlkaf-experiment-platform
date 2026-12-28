package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestDeploymentRecordRejectsPipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readRestoreFile(path)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("accepted pipe instead of a deployment record")
		}
	case <-time.After(time.Second):
		// Release a blocked open even when running against the old implementation.
		if f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
			f.Close()
		}
		t.Fatal("opening recovery evidence blocked on a pipe")
	}
}

func TestRestoreRejectsAmbiguousEvidence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "restore.json")
	for _, body := range []string{
		`{"operations":[{"operation_id":"op","result":"pending","result":"released"}]}`,
		`{"operations":[{"operation_id":"op","result":"pending"}],"operations":[]}`,
	} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readRestoreFile(file); err == nil {
			t.Error("accepted contradictory restore evidence")
		}
	}
}

func TestDeploymentRestore(t *testing.T) {
	var starts atomic.Int32
	settings := remoteTestSettings(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			starts.Add(1)
		}
		http.Error(w, "unexpected replay", 500)
	}))
	var body, freshBody persistence.Submission
	if !t.Run("backup", func(t *testing.T) {
		h, db := replayService(t, settings)
		plan := freezeRemoteTask(t, h)
		body = persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest}
		// The backup contains a committed Run with no external start intent.
		_, err := (persistence.Runs{DB: db}).Accept(t.Context(), persistence.Admission{
			RunID: "original", RequestID: "saved", Source: "api", IdempotencyKey: "test:original",
			PlanGeneration: settings.Generation, AcceptedAt: time.Now(), ArtifactRetention: time.Hour, Submission: body,
		})
		if err != nil {
			t.Fatal(err)
		}
	}) {
		return
	}
	previous := instance.IntakeStore{Root: settings.StateDir, Generation: settings.Generation}
	if _, err := previous.Update("pause"); err != nil {
		t.Fatal(err)
	}
	settings.Generation = "restored"
	t.Setenv("PROVING_GROUND_DATABASE_URL", settings.URL)
	t.Setenv("PROVING_GROUND_RECOVERY_GENERATION", settings.Generation)
	t.Setenv("PROVING_GROUND_READ_ONLY", "false")
	scope := instance.RestoreRecord{RestoreScope: instance.RestoreScope{
		ID: "recovery-1", Point: "backup-1", Previous: previous.Generation, Generation: settings.Generation,
		From: time.Now().UTC().Add(-time.Hour), Until: time.Now().UTC(),
	}, Operations: []instance.RestoreOperation{}}
	file := replayConfig(t, scope)
	apply := func(action string) error { return manageIntake(settings.StateDir, action, file) }
	if err := apply("begin-restore"); err != nil {
		t.Fatal(err)
	}
	if err := apply("begin-restore"); err != nil {
		t.Fatal(err)
	}
	stale := settings
	stale.Generation = previous.Generation
	handler, db, err := configureService(t.Context(), stale, false)
	if db != nil {
		db.Close()
		t.Fatal("stale generation connected to restored database")
	}
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("stale controller ready: %d", rec.Code)
	}
	scope.WindowEvidence = "infra/verified-empty-window"
	scope.LateEffectsExcluded = true
	file = replayConfig(t, scope)
	if err := apply("review-restore"); err != nil {
		t.Fatal(err)
	}
	if err := apply("finish-restore"); err == nil {
		t.Fatal("ignored unclosed Run in restored DB")
	}
	if !t.Run("reconcile", func(t *testing.T) {
		h := startTakeoverChild(t, settings, settings.StateDir)
		if err := apply("finish-restore"); !errors.Is(err, instance.ErrAlreadyHeld) {
			t.Fatalf("finish needs exclusive controller lock: %v", err)
		}
		var old struct {
			ID string `json:"run_id"`
		}
		replayCall(t, h, "runs", "test:original", body, 202, &old)
		if old.ID != "original" {
			t.Fatal(old)
		}
		var problem struct{ Code string }
		replayCall(t, h, "runs", "test:unknown", body, 409, &problem)
		if problem.Code != "submission_generation_changed" {
			t.Fatal(problem)
		}
		replayCall(t, h, "runs", "restored:old-plan", body, 409, &problem)
		if problem.Code != "plan_generation_changed" {
			t.Fatal(problem)
		}
		fresh := freezeRemoteTask(t, h)
		freshBody = persistence.Submission{PlanID: fresh.ID, PlanDigest: fresh.Digest}
		replayCall(t, h, "runs", "restored:blocked", freshBody, 503, nil)
		if err := manageIntake(settings.StateDir, "open", ""); err == nil {
			t.Fatal("opened before confirmation")
		}
	}) {
		return
	}
	if err := apply("finish-restore"); err != nil {
		t.Fatal(err)
	}
	h := startTakeoverChild(t, settings, settings.StateDir)
	replayCall(t, h, "runs", "restored:blocked", freshBody, 503, nil)
	if err := manageIntake(settings.StateDir, "open", ""); err != nil {
		t.Fatal(err)
	}
	replayCall(t, h, "runs", "restored:old-plan", body, 409, nil)
	if starts.Load() != 0 {
		t.Fatal("original task replayed")
	}
	replayCall(t, h, "runs", "restored:blocked", freshBody, 202, nil)
}
