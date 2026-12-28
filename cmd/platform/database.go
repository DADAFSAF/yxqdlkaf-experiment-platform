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
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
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
	load := bootstrap.LoadCatalog
	if settings.Isolated() {
		load = bootstrap.LoadDeclarationCatalog
	}
	return configureWithCatalog(ctx, settings, initialize, load)
}

func configureWithCatalog(ctx context.Context, settings config.DatabaseSettings, initialize bool, load func() (*catalog.Catalog, error)) (http.Handler, *sql.DB, error) {
	if err := settings.ValidateRestore(); err != nil {
		return nil, nil, err
	}
	if settings.ReadOnlyArtifactRoot != "" {
		root, err := publishedBackupRoot(settings.ReadOnlyArtifactRoot)
		if err != nil {
			return nil, nil, err
		}
		settings.ReadOnlyArtifactRoot = root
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
	directory, catalogErr := load()
	if err := ctx.Err(); err != nil {
		return nil, db, err
	}
	if catalogErr != nil {
		if !isolated {
			return nil, db, catalogErr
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
	var ready http.HandlerFunc
	if isolated {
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
				return nil, db, e
			}
			access := persistence.RestoreAccess{SourceDatabase: m.Database, Schema: m.Schema, ScenarioTest: settings.ScenarioTest}
			if e = access.Check(verify, db); e != nil {
				return nil, db, e
			}
			if e = persistence.CheckRestoredIndex(verify, db, m.BackupSnapshot); e != nil {
				return nil, db, e
			}
			ready = restoredReadiness(db, m.Point, mode, access)
		}
	} else {
		// Catalog parsing and schema checks cannot consume the recovery query budget.
		scan, finishScan := context.WithTimeout(ctx, 5*time.Second)
		recovery.pending, recovery.err = gate.Refresh(scan, runs)
		finishScan()
		if recovery.err != nil {
			slog.Error("startup recovery scan failed", "error", recovery.err)
		}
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
	// Recovery must get its own stop budget. Verify the active volume
	// before exposing intake or starting maintenance. Restores use their
	// manifest and must never be scanned as a live publisher.
	if live != nil && recovery.err == nil {
		if err := checkArtifactInventory(ctx, live.lifecycle); err != nil {
			return nil, db, err
		}
	}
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
	if err := transport.RegisterScenarios(handler, persistence.Scenarios{DB: db, RestoreTest: settings.ScenarioTest}, settings.ReadOnly, bootstrap.ScenarioReferenceMappers()); err != nil {
		return nil, db, err
	}
	if err := transport.RegisterPlanQueries(handler, persistence.Plans{DB: db}); err != nil {
		return nil, db, err
	}
	if err := installPreviewWithDeployment(handler, db, settings, recovery.preview, evidenceOpen, directory, submitter != nil); err != nil {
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
	if err := transport.RegisterEvidenceQueries(handler, evidence, evidenceOpen, retention != nil); err != nil {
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
	directory *catalog.Catalog
	preview   *config.PreviewSettings
	pending   []contract.RecoveryRun
	err       error
}

func installPreview(handler *http.ServeMux, db *sql.DB, settings config.DatabaseSettings) error {
	directory, err := bootstrap.LoadCatalog()
	if err != nil {
		return err
	}
	return installPreviewWithDeployment(handler, db, settings, nil, nil, directory, true)
}
func installPreviewWithDeployment(handler *http.ServeMux, db *sql.DB, settings config.DatabaseSettings, deployment *config.PreviewSettings, open transport.OpenEvidenceBody, directory *catalog.Catalog, hasRuntime bool) error {
	var err error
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
			files := previewFiles{persistence.ArtifactIndex{DB: db}, open}
			service, err := bootstrap.RecordingPreview(directory, persistence.Scenarios{DB: db}, freezer, *deployment, files)
			if err != nil {
				return err
			}
			p := retryPreview{noRuntime: !hasRuntime, trafficEnabled: settings.RecordingExecutionPath != "", directory: directory, deployment: deployment, freezer: freezer,
				runs: persistence.Runs{DB: db}, check: func(ctx context.Context, p planner.Snapshot) error {
					return bootstrap.ValidateTrafficPlan(ctx, directory, *deployment, files, p)
				}}
			bootstrap.RequireIndependentReset(&service, p.UnavailableReason(capability.HTTPLoadRef) == "")
			service.CanExecute = p.canExecute
			p.Previewer = service
			preview = p
		}
	}
	return transport.RegisterPreview(handler, directory, preview, bootstrap.DefaultRecordingBudgetMS, settings.Isolated())
}

type retryPreview struct {
	noRuntime      bool
	trafficEnabled bool
	directory      *catalog.Catalog
	transport.Previewer
	deployment *config.PreviewSettings
	freezer    planner.Freezer
	runs       persistence.Runs
	check      func(context.Context, planner.Snapshot) error
}

func requireExecutable(e planner.Execution) error {
	if e.Eligibility != planner.Executable {
		return errors.Join(runtime.ErrUnsupportedPlan, &planner.RelationshipError{Field: "eligibility", Detail: "execution eligibility not frozen; preview again"})
	}
	return nil
}

func (p retryPreview) canExecute(e planner.Execution) bool {
	for _, step := range e.Steps {
		if p.UnavailableReason(step.Capability) != "" {
			return false
		}
	}
	return bootstrap.AllowsExecution(p.directory, *p.deployment, e)
}

func (p retryPreview) trafficReason() string {
	if len(p.deployment.Targets) == 0 {
		return "traffic_not_registered"
	}
	if !p.trafficEnabled {
		return "traffic_preview_only"
	}
	return ""
}

func (p retryPreview) UnavailableReason(ref contract.Ref) string {
	if reason := p.bindingReason(ref); reason != "" {
		return reason
	}
	if p.noRuntime {
		return "runtime_preview_only"
	}
	return ""
}
func (p retryPreview) ModelTargets(ref contract.Ref) []transport.ModelTarget {
	if ref != capability.HTTPTaskRef || p.deployment == nil {
		return nil
	}
	var targets []transport.ModelTarget
	for _, t := range p.deployment.HTTPTasks {
		if m := t.Model; m != nil {
			targets = append(targets, transport.ModelTarget{ScoreInput: m.ScoreInput, Project: t.ProjectID, Target: t.ID, Calls: m.Calls, Context: m.Comparison.ContextField, Fields: m.InputFields})
		}
	}
	return targets
}

func (p retryPreview) bindingReason(ref contract.Ref) string {
	d := p.deployment
	if p.directory != nil {
		if entry, ok := p.directory.Capability(ref); ok && (entry.Spec.Adapter == capability.HTTPRecordAdapter || entry.Spec.Adapter == capability.HTTPReplayAdapter) {
			return p.trafficReason()
		}
	}
	switch ref {
	case capability.HTTPTaskRef:
		if d == nil || len(d.HTTPTasks) == 0 {
			return "http_task_not_registered"
		}
	case capability.HTTPLoadRef:
		if d.Load == nil || len(d.Load.Targets) == 0 {
			return "load_not_registered"
		}
		if d.Load.Execution == nil {
			return "load_preview_only"
		}
		if d.Load.Execution.Unavailable {
			return "load_tool_unavailable"
		}
		for _, target := range d.Load.Targets {
			if !d.Load.Execution.DisabledScripts[target.Script.SHA256] {
				return ""
			}
		}
		return "load_script_unavailable"
	case capability.NetworkLatencyRef:
		if len(d.LatencyTargets) == 0 {
			return "latency_not_registered"
		}
		for _, route := range d.LatencyTargets {
			if route.Control == nil || d.Load == nil || d.Load.Execution == nil || d.Load.Execution.Unavailable {
				continue
			}
			for _, target := range d.Load.Targets {
				if route.LoadTarget == target.Registration && !d.Load.Execution.DisabledScripts[target.Script.SHA256] {
					return ""
				}
			}
		}
		return "latency_preview_only"
	case contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}, contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}:
		return p.trafficReason()
	case capability.ComparisonRef, capability.GeneratorRef:
		if d.Comparison == nil || len(d.Comparison.Targets) == 0 {
			return "comparison_not_registered"
		}
		return comparisonUnavailableReason(ref, d.Comparison)
	}
	return ""
}

// comparisonUnavailableReason keeps preview-only bindings visible until runtime checks are configured.
func comparisonUnavailableReason(ref contract.Ref, comparison *config.ComparisonSettings) string {
	if comparison.Execution == nil {
		return "comparison_preview_only"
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
			err = requireExecutable(source.Execution)
		}
		if err == nil && !p.canExecute(source.Execution) {
			err = runtime.ErrUnsupportedPlan
		}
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
