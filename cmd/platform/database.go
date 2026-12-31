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
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
	"github.com/jackc/pgx/v5/stdlib"
)

func configureService(ctx context.Context, settings config.DatabaseSettings, initialize bool) (http.Handler, *sql.DB, error) {
	load := bootstrap.LoadCatalog
	if settings.Isolated() {
		load = bootstrap.LoadDeclarationCatalog
	}
	return configureWithCatalog(ctx, settings, initialize, load)
}

func configureWithCatalog(ctx context.Context, settings config.DatabaseSettings, initialize bool, load func() (*catalog.Catalog, error)) (http.Handler, *sql.DB, error) {
	if err := prepareDatabaseSettings(&settings, initialize); err != nil {
		return nil, nil, err
	}
	isolated := settings.Isolated()
	if settings.URL == "" {
		slog.Warn("probes only: missing PROVING_GROUND_DATABASE_URL and recovery_generation (PROVING_GROUND_RECOVERY_GENERATION)")
		return platformHandler(), nil, nil
	}

	if !initialize && !isolated {
		store := instance.IntakeStore{Root: settings.StateDir, Generation: settings.Generation}
		if _, err := store.Read(); errors.Is(err, instance.ErrGenerationMismatch) {
			slog.Error("deployment generation mismatch, refusing to start recovery")
			return probeMux(common.CodeV3NotInitialized), nil, nil
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("deployment intake state unavailable, new runs disabled", "error", err)
		}
	}
	db, err := openDeploymentDatabase(ctx, settings, initialize)
	if err != nil || initialize {
		return nil, db, err
	}
	handler, err := startDatabaseService(ctx, db, settings, load)
	return handler, db, err
}

func prepareDatabaseSettings(settings *config.DatabaseSettings, initialize bool) error {
	if err := settings.ValidateRestore(); err != nil {
		return err
	}
	if settings.ReadOnlyArtifactRoot != "" {
		root, err := publishedBackupRoot(settings.ReadOnlyArtifactRoot)
		if err != nil {
			return err
		}
		settings.ReadOnlyArtifactRoot = root
	}
	if initialize && settings.URL == "" {
		return errors.New("explicit initialization requires database deployment settings")
	}
	if initialize && settings.Isolated() {
		return errors.New("isolated deployments cannot initialize the database")
	}
	return nil
}

func openDeploymentDatabase(ctx context.Context, settings config.DatabaseSettings, initialize bool) (*sql.DB, error) {
	connection, err := parseDatabaseConfig(settings.URL)
	if err != nil {
		return nil, err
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
		return db, err
	}

	return db, nil
}

func startDatabaseService(ctx context.Context, db *sql.DB, settings config.DatabaseSettings, load func() (*catalog.Catalog, error)) (http.Handler, error) {
	isolated := settings.Isolated()
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	check := persistence.CheckDeployment
	if isolated {
		check = persistence.CheckSchema
	}
	if err := check(startup, db); err != nil {
		slog.Error("database schema or deployment eligibility check failed", "reason", databaseFailureReason(err))
		return probeMux(common.CodePersistenceUnavailable), nil
	}
	runs := persistence.Runs{DB: db}

	directory, catalogErr := load()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if catalogErr != nil {
		if !isolated {
			return nil, catalogErr
		}
		// Historical reads depend on the restored schema and point, not
		// the execution catalog of the binary used to inspect them.
		slog.Warn("isolated capability catalog unavailable", "error", catalogErr)
		directory = nil
	}
	recovery := startupRecovery{directory: directory}
	var submitter transport.RunSubmitter
	var live *liveArtifacts
	var stop func()
	var err error
	if isolated {
		recovery.restoredReady, err = prepareRestoredService(ctx, db, &settings)
	} else {
		gate := &runtime.AdmissionGate{}
		// Catalog parsing and schema checks cannot consume the recovery query budget.
		scan, finishScan := context.WithTimeout(ctx, 5*time.Second)
		recovery.pending, recovery.err = gate.Refresh(scan, runs)
		finishScan()
		if recovery.err != nil {
			slog.Error("startup recovery scan failed", "error", recovery.err)
		}
		submitter, live, stop, err = assembleRecording(ctx, runs, gate, settings, &recovery)
	}
	if err != nil {
		return nil, err
	}
	return recovery.installService(ctx, settings, runs, submitter, live, stop)
}

func prepareRestoredService(ctx context.Context, db *sql.DB, settings *config.DatabaseSettings) (http.HandlerFunc, error) {
	mode, scope := "read_only", "readonly"
	if settings.ScenarioTest {
		mode, scope = "scenario_test", "scenario_test"
	}
	// Preserve the original read-only cursor namespace and isolate test copies.
	settings.Generation = scope + "\x00" + settings.RestoredManifestSHA256 + "\x00" + settings.Generation
	if settings.ReadOnlyArtifactRoot != "" {
		verify, finish := context.WithTimeout(ctx, defaultMaintenanceTimeout)
		defer finish()
		m, e := readManifest(verify, settings.ReadOnlyArtifactRoot, settings.RestoredManifestSHA256)
		if e != nil {
			return nil, e
		}
		access := persistence.RestoreAccess{SourceDatabase: m.Database, Schema: m.Schema, ScenarioTest: settings.ScenarioTest}
		if e = access.Check(verify, db); e != nil {
			return nil, e
		}
		if e = persistence.CheckRestoredIndex(verify, db, m.BackupSnapshot); e != nil {
			return nil, e
		}
		return restoredReadiness(db, m.Point, mode, access), nil
	}
	return nil, nil
}

func (recovery startupRecovery) installService(ctx context.Context, settings config.DatabaseSettings, runs persistence.Runs, submitter transport.RunSubmitter, live *liveArtifacts, stop func()) (http.Handler, error) {
	db := runs.DB
	isolated := settings.Isolated()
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
	// Recovery must get its own stop budget. Verify the active volume
	// before exposing intake or starting maintenance. Restores use their
	// manifest and must never be scanned as a live publisher.
	if live != nil && recovery.err == nil {
		if err := checkArtifactInventory(ctx, live.lifecycle); err != nil {
			return nil, err
		}
	}
	mux, err := recovery.runHandler(runs, settings, submitter, evidenceOpen)
	if err != nil {
		return nil, err
	}
	if settings.ReadOnlyArtifactRoot != "" {
		volume, err := artifact.OpenReadOnlyVolume(settings.ReadOnlyArtifactRoot)
		if err != nil {
			return nil, err
		}
		evidenceOpen = func(ctx context.Context, indexed persistence.IndexedArtifact) (io.ReadCloser, error) {
			return volume.OpenVerified(ctx, indexed.Body)
		}
		stop = func() { volume.Close() }
	}
	if recovery.err != nil {
		live = nil
	}
	if err := recovery.registerArtifactRoutes(mux, db, isolated, live, evidenceOpen); err != nil {
		return nil, err
	}
	stop, err = recovery.activateService(ctx, settings, db, submitter, live, stop)
	if err != nil {
		return nil, err
	}
	installed = true
	var handler http.Handler = mux
	if stop != nil {
		handler = &serviceWithShutdown{Handler: handler, stop: stop}
	}
	return handler, nil
}

func startOnlineBackup(ctx context.Context, settings config.DatabaseSettings, db *sql.DB, submitter transport.RunSubmitter, live *liveArtifacts) (func(), error) {
	active, ok := submitter.(*runtime.TrafficRuntime)
	if !ok {
		return nil, errors.New("online backup requires the active runtime")
	}
	return startMaintenance(ctx, &onlineMaintenance{settings: settings, index: persistence.ArtifactIndex{DB: db}, lifecycle: live.lifecycle, status: active.IntakeStatus})
}

func (recovery startupRecovery) runHandler(runs persistence.Runs, settings config.DatabaseSettings, submitter transport.RunSubmitter, evidenceOpen transport.OpenEvidenceBody) (*http.ServeMux, error) {
	ready := recovery.restoredReady
	code := common.CodeV3NotInitialized
	switch {
	case recovery.err != nil:
		code = common.CodePersistenceUnavailable
	case len(recovery.pending) != 0:
		code = common.CodeRunRecoveryInProgress
		slog.Info("original runs require recovery", "runs", len(recovery.pending))
	}
	if liveRuntime, ok := submitter.(*runtime.TrafficRuntime); ok && recovery.err == nil {
		ready = releaseReadiness(settings, deploymentReadiness(runs.DB, liveRuntime.IntakeStatus))
	}
	if submitter == nil && !settings.Isolated() && recovery.err == nil && len(recovery.pending) == 0 {
		ready = queryReadiness(settings, runs.DB)
	}
	handler := serviceProbes(code, ready)
	if err := recovery.registerRunRoutes(handler, runs, settings, submitter, evidenceOpen); err != nil {
		return nil, err
	}
	return handler, nil
}

func (recovery startupRecovery) registerRunRoutes(handler *http.ServeMux, runs persistence.Runs, settings config.DatabaseSettings, submitter transport.RunSubmitter, evidenceOpen transport.OpenEvidenceBody) error {
	db := runs.DB
	isolated := settings.Isolated()
	if err := transport.RegisterRunQueries(handler, runs, settings.Generation); err != nil {
		return err
	}
	if err := transport.RegisterScenarios(handler, persistence.Scenarios{DB: db, RestoreTest: settings.ScenarioTest}, settings.ReadOnly, bootstrap.ScenarioReferenceMappers()); err != nil {
		return err
	}
	if err := transport.RegisterPlanQueries(handler, persistence.Plans{DB: db}); err != nil {
		return err
	}
	if err := recovery.installPreview(handler, db, settings, evidenceOpen, submitter != nil); err != nil {
		return err
	}
	if err := transport.RegisterRunReports(handler, persistence.Evaluations{DB: db}, settings.Generation); err != nil {
		return err
	}
	transport.RegisterBaselines(handler, persistence.Evaluations{DB: db}, isolated || recovery.err != nil)
	transport.RegisterReassessments(handler, persistence.Evaluations{DB: db}, isolated, submitter != nil && recovery.err == nil)
	transport.RegisterRunSubmission(handler, submitter, isolated)
	reviewService, _ := submitter.(transport.RunReconciler)
	transport.RegisterReconciliation(handler, runs, reviewService, isolated || recovery.err != nil)
	canceller, _ := submitter.(transport.RunCanceller)
	transport.RegisterRunCancellation(handler, canceller, isolated, settings.Generation)
	return nil
}

func (recovery startupRecovery) registerArtifactRoutes(handler *http.ServeMux, db *sql.DB, isolated bool, live *liveArtifacts, evidenceOpen transport.OpenEvidenceBody) error {
	evidence := persistence.RunEvidenceReader{Artifacts: persistence.ArtifactIndex{DB: db}}
	var pub *artifact.Publisher
	var retention *artifact.Lifecycle
	var filter artifact.UploadFilter
	if live != nil {
		pub, filter = live.pub, live.filter
		if !isolated {
			retention = live.lifecycle
		}
	}
	transport.RegisterSamples(handler, persistence.ArtifactIndex{DB: db}, pub, filter, evidenceOpen)
	transport.RegisterConsoleHistory(handler, persistence.ConsoleHistory{DB: db}, isolated || recovery.err != nil)
	transport.RegisterRetrospectives(handler, persistence.Retrospectives{DB: db}, evidence, evidenceOpen, isolated || recovery.err != nil)
	transport.RegisterRetention(handler, evidence, retention)
	return transport.RegisterEvidenceQueries(handler, evidence, evidenceOpen, retention != nil)
}

type startupRecovery struct {
	restoredReady http.HandlerFunc
	directory     *catalog.Catalog
	preview       *config.PreviewSettings
	pending       []contract.RecoveryRun
	err           error
}

type serviceWithShutdown struct {
	http.Handler
	stop func()
}

// Shutdown releases the service resources before the caller closes the database.
func (s *serviceWithShutdown) Shutdown() { s.stop() }

func checkArtifactInventory(ctx context.Context, lifecycle *artifact.Lifecycle) error {
	scan, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	report, err := lifecycle.ScanInventory(scan)
	if err != nil {
		return err
	}
	if len(report.Orphans)+len(report.Missing)+len(report.Corrupt) == 0 {
		return nil
	}
	slog.Warn("startup artifact inventory", "orphan_count", len(report.Orphans), "missing_count", len(report.Missing), "corrupt_count", len(report.Corrupt))
	for _, key := range report.Orphans {
		slog.Warn("unindexed artifact retained", "body_key", key)
	}
	for _, ref := range report.Missing {
		slog.Warn("indexed artifact missing", "file_id", ref.ID, "version", ref.Version)
	}
	for _, ref := range report.Corrupt {
		slog.Warn("indexed artifact type or size mismatch", "file_id", ref.ID, "version", ref.Version)
	}
	return nil
}

type liveArtifacts struct {
	lifecycle *artifact.Lifecycle
	pub       *artifact.Publisher
	open      transport.OpenEvidenceBody
	filter    artifact.UploadFilter
}

func (recovery startupRecovery) activateService(ctx context.Context, settings config.DatabaseSettings, db *sql.DB, submitter transport.RunSubmitter, live *liveArtifacts, stop func()) (func(), error) {
	isolated := settings.Isolated()
	if live != nil && settings.BackupRoot != "" && !isolated {
		finish, err := startOnlineBackup(ctx, settings, db, submitter, live)
		if err != nil {
			return stop, err
		}
		stopRuntime := stop
		stop = func() { finish(); stopRuntime() }
	}
	if recovery.canStartIntake(isolated) {
		if err := startIntake(ctx, settings, db, submitter); err != nil {
			return stop, err
		}
	}
	return stop, nil
}
