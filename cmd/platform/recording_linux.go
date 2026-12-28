package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func assembleRecording(parent context.Context, runs persistence.Runs, gate *runtime.AdmissionGate, settings config.DatabaseSettings, recovery *startupRecovery) (transport.RunSubmitter, *liveArtifacts, func(), error) {
	if settings.Isolated() {
		return nil, nil, nil, nil
	}
	preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
	if err != nil {
		return nil, nil, nil, err
	}
	recovery.preview = preview
	if preview == nil && settings.RecordingExecutionPath != "" {
		return nil, nil, nil, errors.New("recording execution requires deployed preview bindings")
	}
	loadEnabled := preview != nil && preview.Load != nil && preview.Load.Execution != nil
	comparisonEnabled := preview != nil && preview.Comparison != nil && preview.Comparison.Execution != nil
	tasksEnabled := preview != nil && len(preview.HTTPTasks) > 0
	assetsOnly := !tasksEnabled && !loadEnabled && !comparisonEnabled && settings.RecordingExecutionPath == ""
	if preview == nil || (assetsOnly && (settings.ArtifactRoot == "" || settings.ReadOnlyArtifactRoot != "")) {
		return nil, nil, nil, nil
	}
	root := settings.ArtifactRoot
	var local *config.RecordingExecutionSettings
	if settings.RecordingExecutionPath != "" {
		value, err := config.ReadRecordingExecution(settings.RecordingExecutionPath)
		if err != nil {
			return nil, nil, nil, err
		}
		local, root = &value, value.ArtifactRoot
	}
	if root == "" {
		return nil, nil, nil, errors.New("execution requires a deployment-owned artifact root")
	}
	dir := recovery.directory
	if dir == nil {
		dir, err = bootstrap.LoadCatalog()
		if err != nil {
			return nil, nil, nil, err
		}
	}
	policies, err := bootstrap.ExecutionPolicies(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	bodies, err := artifact.OpenLocalStore(root)
	if err != nil {
		return nil, nil, nil, err
	}
	index := persistence.ArtifactIndex{DB: runs.DB}
	publisher, err := artifact.NewPublisher(bodies, index)
	if err != nil {
		bodies.Close()
		return nil, nil, nil, err
	}
	lifecycle, err := artifact.NewLifecycle(publisher, index)
	if err != nil {
		bodies.Close()
		return nil, nil, nil, err
	}
	open := func(ctx context.Context, indexed persistence.IndexedArtifact) (io.ReadCloser, error) {
		return lifecycle.Open(ctx, indexed.Ref)
	}
	// File validation and version pinning are available before a tool can run.
	// Keep raw flow conversion, execution and maintenance disabled in this mode.
	if assetsOnly {
		return nil, &liveArtifacts{pub: publisher, open: open, lifecycle: lifecycle}, func() { bodies.Close() }, nil
	}
	bindings := make(map[dispatch.Binding]dispatch.ProviderBinding)
	var history bootstrap.RetainedControls
	if recovery.err == nil {
		history = bootstrap.PendingControls(recovery.pending)
	}
	if err := registerLatency(dir, preview.LatencyTargets, bindings, history); err != nil {
		bodies.Close()
		return nil, nil, nil, err
	}
	limits := map[string]int{}
	if tasksEnabled || loadEnabled {
		limits[capability.HTTPTaskExecutor] = 1
	}
	if local != nil || loadEnabled || comparisonEnabled {
		n, _, _, e := preview.ProcessSlots.Limits()
		if e != nil {
			bodies.Close()
			return nil, nil, nil, e
		}
		limits[capability.NativeExecutor] = n
	}
	pools, err := executor.NewStartPools(limits)
	if err != nil {
		bodies.Close()
		return nil, nil, nil, err
	}
	if tasksEnabled {
		if e := registerHTTPTasks(dir, preview.HTTPTasks, pools[capability.HTTPTaskExecutor], bindings, history); e != nil {
			bodies.Close()
			return nil, nil, nil, e
		}
	}
	var native *executor.LocalProcesses
	if local != nil {
		native, err = registerLocalTraffic(pools[capability.NativeExecutor], dir, *preview, *local, lifecycle, index, bindings)
		if err != nil {
			bodies.Close()
			return nil, nil, nil, err
		}
	}
	if loadEnabled {
		native, err = registerLoad(pools[capability.NativeExecutor], native, dir, *preview, local, lifecycle, index, bindings)
		if err != nil {
			bodies.Close()
			return nil, nil, nil, err
		}
	}
	if comparisonEnabled {
		native, err = registerComparison(pools[capability.NativeExecutor], native, dir, *preview, local, lifecycle, index, bindings)
		if err != nil {
			bodies.Close()
			return nil, nil, nil, err
		}
	}
	history.RetainProcesses(dir, bindings)
	router, err := dispatch.New(bindings, bootstrap.StartGuard(dir, runs.ValidateStartDispatch), runs.ValidateControlDispatch)
	if err != nil {
		bodies.Close()
		return nil, nil, nil, err
	}
	if loadEnabled {
		routes := make(map[contract.ObservationBinding]dispatch.Observer)
		for _, target := range preview.Load.Targets {
			if target.Reader == nil {
				continue
			}
			httpReader, err := executor.NewBoundHTTP(target.Reader.Origin, pools[capability.NativeExecutor])
			if err != nil {
				bodies.Close()
				return nil, nil, nil, err
			}
			routes[bootstrap.ObservationBinding(*target.Reader)] = provider.RequestCounter{HTTP: httpReader}
		}
		router = router.WithObservers(runs, routes)
	}
	ctx, cancel := context.WithCancel(parent)
	intake := instance.IntakeStore{Root: settings.StateDir, Generation: settings.Generation}
	runs.HoldTarget = gate.HoldTarget
	service := &runtime.TrafficRuntime{Policies: policies, DeploymentPaused: intake.Paused, Parent: ctx, Gate: gate, Store: runs, Plans: persistence.Plans{DB: runs.DB}, Lifecycle: lifecycle,
		Dispatch:  runtime.RecordedDispatch{Ledger: runs, Router: router},
		Collector: provider.RecordingCollector{Executor: native, Artifacts: publisher}, Generation: settings.Generation,
		LoadCollector:       provider.K6Collector{Executor: native, Artifacts: publisher},
		ReplayCollector:     provider.ReplayCollector{Executor: native, Artifacts: publisher},
		ComparisonCollector: provider.ComparisonCollector{Executor: native, Artifacts: publisher},
		GeneratorCollector:  provider.GeneratorCollector{Executor: native, Artifacts: publisher},
		CheckPlan: func(ctx context.Context, plan planner.Snapshot) error {
			if err := requireExecutable(plan.Execution); err != nil {
				return err
			}
			for _, step := range plan.Execution.Steps {
				key := dispatch.Binding{Provider: step.Binding.ProviderImplementation, Executor: step.Binding.ExecutorImplementation, Digest: step.Binding.ContractDigest}
				if bindings[key].Start == nil {
					return errors.Join(runtime.ErrUnsupportedPlan, &planner.RelationshipError{Step: step.ID, Field: "provider", Detail: "original start binding unavailable"})
				}
			}
			return bootstrap.ValidateTrafficPlan(ctx, dir, *preview, previewFiles{index, open}, plan)
		},
		ReportError: func(err error) {
			slog.Error("execution remains isolated for reconciliation", "error", err)
		}}
	service.Resets = &runtime.ResetStage{Store: runs, Lifecycle: lifecycle, Index: index}
	if err := bootstrap.BindIndependentReset(service.Resets, runs, *preview, pools[capability.HTTPTaskExecutor]); err != nil {
		cancel()
		bodies.Close()
		return nil, nil, nil, err
	}
	reconciler := runtime.TrafficRecovery{MarkReview: runs.MarkReview, Policies: policies, Resets: service.Resets, Plans: service.Plans, Store: runs, Dispatch: service.Dispatch, Lifecycle: lifecycle}
	if native != nil {
		reconciler.ReleaseOriginal = router.ReleaseRecovered
		reconciler.CleanOriginal = router.CleanRecovered
		recovered := executor.RecoveredOutputs{Processes: native}
		reconciler.GeneratorCollector = provider.GeneratorCollector{Executor: recovered, Artifacts: publisher}
		reconciler.ComparisonCollector = provider.ComparisonCollector{Executor: recovered, Artifacts: publisher}
		reconciler.LoadCollector = provider.K6Collector{Executor: executor.RecoveredOutputs{Processes: native}, Artifacts: publisher}
	}
	if recovery.err == nil && len(recovery.pending) > 0 {
		deadline, cancel := context.WithTimeout(ctx, 12*time.Second)
		err := reconciler.Sweep(deadline, recovery.pending)
		cancel()
		// Restoring missing read receipts must never consume the stop budget.
		restore, finish := context.WithTimeout(ctx, 5*time.Second)
		for _, pending := range recovery.pending {
			if err := runs.CloseInterruptedCollections(restore, pending.RunID); err != nil {
				slog.Warn("incomplete collection requires reconciliation", "run_id", pending.RunID, "error", err)
			}
		}
		finish()
		if err != nil {
			slog.Warn("original traffic execution requires further reconciliation", "error", err)
		}
		verify, cancel := context.WithTimeout(ctx, 5*time.Second)
		recovery.pending, recovery.err = gate.Refresh(verify, runs)
		cancel()
	}
	var reviewDone chan struct{}
	if recovery.err == nil {
		service.Reviews = &runtime.ReviewWorker{Store: runs, Recovery: reconciler, Wake: make(chan struct{}, 1)}
		reviewDone = make(chan struct{})
		go func() { defer close(reviewDone); service.WatchReviews() }()
	}
	var evaluationDone chan struct{}
	if recovery.err == nil {
		evaluationDone = make(chan struct{})
		worker := evaluation.Worker{Repository: persistence.Evaluations{DB: runs.DB}, Artifacts: lifecycle,
			OnError: func(error) { slog.Error("traffic evaluation work remains pending") }}
		go func() { defer close(evaluationDone); worker.Run(ctx) }()
	}
	return service, &liveArtifacts{pub: publisher, open: open, filter: sampleFilter(), lifecycle: lifecycle}, func() {
		cancel()
		service.Shutdown()
		if reviewDone != nil {
			<-reviewDone
		}
		if evaluationDone != nil {
			<-evaluationDone
		}
		bodies.Close()
	}, nil
}

func registerLocalTraffic(pool *executor.StartPool, directory *catalog.Catalog, preview config.PreviewSettings, settings config.RecordingExecutionSettings,
	lifecycle *artifact.Lifecycle, index persistence.ArtifactIndex, bindings map[dispatch.Binding]dispatch.ProviderBinding) (*executor.LocalProcesses, error) {
	listen, err := netip.ParseAddrPort(settings.Listen)
	if err != nil || !listen.Addr().IsLoopback() || listen.Port() == 0 {
		return nil, errors.New("recording listener must use loopback and a nonzero port")
	}
	tool, err := os.Stat(settings.Executable)
	if err != nil || !tool.Mode().IsRegular() || tool.Size() <= 0 {
		return nil, errors.New("registered recording executable is unavailable")
	}
	recordingKeys, err := bootstrap.RecordingBindings(directory, preview)
	if err != nil {
		return nil, err
	}
	replayKeys, err := bootstrap.ReplayBindings(directory, preview)
	if err != nil {
		return nil, err
	}
	_, inspect, stop, err := preview.ProcessSlots.Limits()
	if err != nil {
		return nil, err
	}

	native, err := executor.NewLocalProcesses(pool, settings.Workspace, settings.CgroupRoot, inspect, stop)
	if err != nil {
		return nil, err
	}
	recorder, err := provider.NewProcess(native, provider.RecordingStrategy{Executable: settings.Executable,
		ListenAddress: listen, MaxExecutableBytes: tool.Size(), MaxLogBytes: 65536})
	if err != nil {
		return nil, err
	}
	replayer, err := provider.NewProcess(native, provider.ReplayStrategy{Executable: settings.Executable,
		MaxExecutableBytes: tool.Size(), MaxLogBytes: 65536, Artifacts: lifecycle, Uses: index})
	if err != nil {
		return nil, err
	}
	for _, recording := range recordingKeys {
		bindings[recording] = dispatch.ProviderBinding{Start: recorder, Control: recorder, OutageStop: recorder}
	}
	for _, replay := range replayKeys {
		bindings[replay] = dispatch.ProviderBinding{Start: replayer, Control: replayer, OutageStop: replayer}
	}
	return native, nil
}
