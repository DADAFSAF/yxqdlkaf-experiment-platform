package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func configureService(ctx context.Context, settings config.DatabaseSettings, initialize bool) (http.Handler, *sql.DB, error) {
	if err := settings.ValidateRestore(); err != nil {
		return nil, nil, err
	}
	isolated := settings.Isolated()
	if settings.URL == "" {
		if initialize {
			return nil, nil, errors.New("explicit initialization requires database deployment settings")
		}
		return platformHandler(), nil, nil
	}
	if isolated && initialize {
		return nil, nil, errors.New("isolated deployments cannot initialize the database")
	}
	if !initialize && !isolated {
		store := instance.IntakeStore{Root: settings.StateDir, Generation: settings.Generation}
		if _, err := store.Read(); errors.Is(err, instance.ErrGenerationMismatch) {
			slog.Error("deployment generation mismatch, refusing to start recovery")
			return probeMux(common.CodeV3NotInitialized), nil, nil
		} else if err != nil {
			slog.Warn("deployment intake state unavailable, new runs disabled", "error", err)
		}
	}
	connection, err := pgx.ParseConfig(settings.URL)
	if err != nil {
		return nil, nil, errors.New("invalid PostgreSQL deployment URL")
	}
	if settings.ReadOnly {
		connection.RuntimeParams["default_transaction_read_only"] = "on"
	}
	db := stdlib.OpenDB(*connection)
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	if initialize {
		timeout, cancel := context.WithTimeout(ctx, defaultMaintenanceTimeout)
		defer cancel()
		err := persistence.InitializeSchema(timeout, db, func(c context.Context) error {
			return migrationBackup(c, settings, db, os.Stdout)
		})
		return nil, db, err
	}

	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	check := persistence.CheckDeployment
	if isolated {
		check = persistence.CheckSchema
	}
	if err := check(startup, db); err != nil {
		slog.Error("database schema or deployment eligibility check failed")
		return probeMux(common.CodePersistenceUnavailable), db, nil
	}
	runs := persistence.Runs{DB: db}
	gate := &runtime.AdmissionGate{}
	var recovery startupRecovery
	var submitter transport.RunSubmitter
	var live *liveArtifacts
	var stop func()
	var ready http.HandlerFunc
	if isolated {
		mode, scope := "read_only", "readonly"
		if settings.ScenarioTest {
			mode, scope = "scenario_test", "scenario_test"
		}
		// Preserve the original read-only cursor namespace and isolate test copies.
		settings.Generation = scope + "\x00" + settings.RestoredManifestSHA256 + "\x00" + settings.Generation
		if settings.ReadOnlyArtifactRoot != "" {
			m, e := readManifest(ctx, settings.ReadOnlyArtifactRoot, settings.RestoredManifestSHA256)
			if e != nil {
				return nil, db, e
			}
			if settings.ScenarioTest {
				if e = persistence.CheckScenarioTestRole(ctx, db, m.Database); e != nil {
					return nil, db, e
				}
			}
			if e = persistence.CheckRestoredIndex(ctx, db, m.BackupSnapshot); e != nil {
				return nil, db, e
			}
			ready = restoredReadiness(db, m.Point, mode)
		}
	} else {
		recovery.pending, recovery.err = gate.Refresh(startup, runs)
		submitter, live, stop, err = assembleRecording(ctx, runs, gate, settings, &recovery)
		if err != nil {
			return nil, db, err
		}
	}
	var evidenceOpen transport.OpenEvidenceBody
	if live != nil {
		evidenceOpen = live.open
	}
	installed := false
	defer func() {
		if !installed && stop != nil {
			stop()
		}
	}()
	code := common.CodeV3NotInitialized
	switch {
	case recovery.err != nil:
		code = common.CodePersistenceUnavailable
	case len(recovery.pending) != 0:
		code = common.CodeRunRecoveryInProgress
		slog.Info("original runs require recovery", "runs", len(recovery.pending))
	}
	if liveRuntime, ok := submitter.(*runtime.TrafficRuntime); ok && recovery.err == nil {
		ready = releaseReadiness(settings, deploymentReadiness(db, liveRuntime.IntakeStatus))
	}
	handler := serviceProbes(code, ready)
	if err := transport.RegisterRunQueries(handler, runs, settings.Generation); err != nil {
		return nil, db, err
	}
	if err := transport.RegisterScenarios(handler, persistence.Scenarios{DB: db, RestoreTest: settings.ScenarioTest}, settings.ReadOnly); err != nil {
		return nil, db, err
	}
	if err := transport.RegisterPlanQueries(handler, persistence.Plans{DB: db}); err != nil {
		return nil, db, err
	}
	if err := installPreviewWithDeployment(handler, db, settings, recovery.preview); err != nil {
		return nil, db, err
	}
	if err := transport.RegisterRunReports(handler, persistence.Evaluations{DB: db}, settings.Generation); err != nil {
		return nil, db, err
	}
	transport.RegisterBaselines(handler, persistence.Evaluations{DB: db}, isolated || recovery.err != nil)
	transport.RegisterReassessments(handler, persistence.Evaluations{DB: db}, isolated, submitter != nil && recovery.err == nil)
	transport.RegisterRunSubmission(handler, submitter, isolated)
	reviewService, _ := submitter.(transport.RunReconciler)
	transport.RegisterReconciliation(handler, runs, reviewService, isolated || recovery.err != nil)
	canceller, _ := submitter.(transport.RunCanceller)
	transport.RegisterRunCancellation(handler, canceller, isolated, settings.Generation)
	if settings.ReadOnlyArtifactRoot != "" {
		volume, err := artifact.OpenReadOnlyVolume(settings.ReadOnlyArtifactRoot)
		if err != nil {
			return nil, db, err
		}
		evidenceOpen = func(ctx context.Context, indexed persistence.IndexedArtifact) (io.ReadCloser, error) {
			return volume.OpenVerified(ctx, indexed.Body)
		}
		stop = func() { volume.Close() }
	}
	evidence := persistence.RunEvidenceReader{Artifacts: persistence.ArtifactIndex{DB: db}}
	if recovery.err != nil {
		live = nil
	}
	var pub *artifact.Publisher
	var filter artifact.UploadFilter
	if live != nil {
		pub, filter = live.pub, live.filter
	}
	transport.RegisterSamples(handler, persistence.ArtifactIndex{DB: db}, pub, filter, evidenceOpen)
	transport.RegisterConsoleHistory(handler, persistence.ConsoleHistory{DB: db}, isolated || recovery.err != nil)
	transport.RegisterRetrospectives(handler, persistence.Retrospectives{DB: db}, evidence, evidenceOpen, isolated || recovery.err != nil)
	if err := transport.RegisterEvidenceQueries(handler, evidence, evidenceOpen); err != nil {
		return nil, db, err
	}
	if live != nil && settings.BackupRoot != "" && !isolated {
		active, ok := submitter.(*runtime.TrafficRuntime)
		if !ok {
			return nil, db, errors.New("online backup requires the active runtime")
		}
		finish, e := startMaintenance(ctx, &onlineMaintenance{settings: settings, index: persistence.ArtifactIndex{DB: db}, lifecycle: live.lifecycle, status: active.IntakeStatus})
		if e != nil {
			return nil, db, e
		}
		stopRuntime := stop
		stop = func() { finish(); stopRuntime() }
	}
	installed = true
	if stop != nil {
		return &serviceWithShutdown{Handler: handler, stop: stop}, db, nil
	}
	return handler, db, nil
}

type startupRecovery struct {
	preview *config.PreviewSettings
	pending []contract.RecoveryRun
	err     error
}

func installPreview(handler *http.ServeMux, db *sql.DB, settings config.DatabaseSettings) error {
	return installPreviewWithDeployment(handler, db, settings, nil)
}
func installPreviewWithDeployment(handler *http.ServeMux, db *sql.DB, settings config.DatabaseSettings, deployment *config.PreviewSettings) error {
	directory, err := bootstrap.LoadCatalog()
	if err != nil {
		return err
	}
	var preview transport.Previewer
	if !settings.Isolated() {
		if deployment == nil {
			deployment, err = config.ReadPreviewSettings(settings.PreviewBindingsPath)
		}
		if err != nil {
			return err
		}
		if deployment != nil {
			freezer := planner.Freezer{
				Store:             persistence.Plans{DB: db},
				CurrentGeneration: func(context.Context) (string, error) { return settings.Generation, nil },
			}
			service, err := bootstrap.RecordingPreview(directory, persistence.Scenarios{DB: db}, freezer, *deployment, persistence.ArtifactIndex{DB: db})
			if err != nil {
				return err
			}
			preview = retryPreview{Previewer: service, deployment: deployment, freezer: freezer,
				runs: persistence.Runs{DB: db}, check: func(ctx context.Context, p planner.Snapshot) error {
					return bootstrap.ValidateTrafficPlan(ctx, directory, *deployment, persistence.ArtifactIndex{DB: db}, p)
				}}
		}
	}
	return transport.RegisterPreview(handler, directory, preview, bootstrap.DefaultRecordingBudgetMS, settings.Isolated())
}

type retryPreview struct {
	transport.Previewer
	deployment *config.PreviewSettings
	freezer    planner.Freezer
	runs       persistence.Runs
	check      func(context.Context, planner.Snapshot) error
}

func (p retryPreview) UnavailableReason(ref contract.Ref) string {
	d := p.deployment
	switch ref {
	case capability.HarnessTaskRef:
		if d.Harness == nil || len(d.Harness.Targets) == 0 {
			return "harness_not_registered"
		}
	case capability.HTTPLoadRef:
		if d.Load == nil || len(d.Load.Targets) == 0 {
			return "load_not_registered"
		}
	case capability.NetworkLatencyRef:
		if len(d.LatencyTargets) == 0 {
			return "latency_not_registered"
		}
	case contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}, contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}:
		if len(d.Targets) == 0 {
			return "traffic_not_registered"
		}
	case capability.ComparisonRef, capability.GeneratorRef:
		if d.Comparison == nil || len(d.Comparison.Targets) == 0 {
			return "comparison_not_registered"
		}
		return comparisonUnavailableReason(ref, d.Comparison)
	}
	if ref.Version == "v1" && (ref.ID == "infra.middleware.preflight" || ref.ID == "infra.middleware.deploy") {
		if len(d.Middleware) == 0 {
			return "middleware_not_registered"
		}
		if !d.MiddlewareExecution {
			return "middleware_preview_only"
		}
	}
	return ""
}

// comparisonUnavailableReason keeps preview-only bindings visible until runtime checks are configured.
func comparisonUnavailableReason(ref contract.Ref, comparison *config.ComparisonSettings) string {
	if comparison.Execution == nil {
		return ""
	}
	cfg := comparison.Execution
	if cfg.Unavailable {
		return "comparison_runtime_unavailable"
	}
	if ref == capability.ComparisonRef {
		return ""
	}
	reason := "generator_not_registered"
	for _, target := range comparison.Targets {
		if target.GeneratorSHA256 == "" {
			continue
		}
		if !cfg.DisabledGenerators[target.GeneratorSHA256] {
			return ""
		}
		reason = "generator_unavailable"
	}
	return reason
}

func (p retryPreview) RefreshRetry(ctx context.Context, run, id string) (planner.Snapshot, error) {
	var source planner.Snapshot
	ref, err := p.freezer.Preview(ctx, func(ctx context.Context) (contract.Ref, planner.Execution, error) {
		var err error
		source, err = p.runs.RetrySource(ctx, run, id)
		if err == nil {
			err = p.check(ctx, source)
		}
		return source.Scenario, source.Execution, err
	})
	source.PlanRef = ref
	return source, err
}

type serviceWithShutdown struct {
	http.Handler
	stop func()
}

func (s *serviceWithShutdown) Shutdown() { s.stop() }

type liveArtifacts struct {
	lifecycle *artifact.Lifecycle
	pub       *artifact.Publisher
	open      transport.OpenEvidenceBody
	filter    artifact.UploadFilter
}
