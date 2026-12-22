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
	if preview == nil || !loadEnabled && !comparisonEnabled && preview.Harness == nil && len(preview.Middleware) == 0 && settings.RecordingExecutionPath == "" {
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
	dir, err := bootstrap.LoadCatalog()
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
	bindings := make(map[dispatch.Binding]dispatch.ProviderBinding)
	if err := registerLatency(dir, preview.LatencyTargets, bindings); err != nil {
		bodies.Close()
		return nil, nil, nil, err
	}
	limits := map[string]int{}
	if len(preview.Middleware) > 0 {
		limits["infra-http"] = 1
	}
	if local != nil || loadEnabled || comparisonEnabled {
		n, _, _, e := preview.ProcessSlots.Limits()
		if e != nil {
			bodies.Close()
			return nil, nil, nil, e
		}
		limits[capability.NativeExecutor] = n
	}
	if preview.Harness != nil {
		n, _, _, e := preview.Harness.HTTPSlots.Limits()
		if e != nil {
			bodies.Close()
			return nil, nil, nil, e
		}
		limits[capability.HarnessExecutor] = n
	}
	pools, err := executor.NewStartPools(limits)
	if err != nil {
		bodies.Close()
		return nil, nil, nil, err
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
	if preview.Harness != nil {
		remoteBinding, err := bootstrap.HarnessControlBinding(dir, preview.Harness)
		if err != nil {
			bodies.Close()
			return nil, nil, nil, err
		}
		channel, err := executor.NewHarnessHTTPWithPool(*preview.Harness, pools[capability.HarnessExecutor])
		if err != nil {
			bodies.Close()
			return nil, nil, nil, err
		}
		harness := provider.Harness{Executor: channel}
		bindings[remoteBinding] = dispatch.ProviderBinding{Start: harness, Control: harness, OutageStop: harness}
	}
	router, err := bootstrap.MiddlewareDispatcher(preview.Middleware, runs, pools["infra-http"], bindings, bootstrap.StartGuard(dir, runs.ValidateStartDispatch), preview.MiddlewareExecution)
	if err != nil {
		bodies.Close()
		return nil, nil, nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	intake := instance.IntakeStore{Root: settings.StateDir, Generation: settings.Generation}
	service := &runtime.TrafficRuntime{DeploymentPaused: intake.Paused, Parent: ctx, Gate: gate, Store: runs, Plans: persistence.Plans{DB: runs.DB}, Lifecycle: lifecycle,
		Dispatch:  runtime.RecordedDispatch{Ledger: runs, Router: router},
		Collector: provider.RecordingCollector{Executor: native, Artifacts: publisher}, Generation: settings.Generation,
		LoadCollector:       provider.K6Collector{Executor: native, Artifacts: publisher},
		ReplayCollector:     provider.ReplayCollector{Executor: native, Artifacts: publisher},
		ComparisonCollector: provider.ComparisonCollector{Executor: native, Artifacts: publisher},
		GeneratorCollector:  provider.GeneratorCollector{Executor: native, Artifacts: publisher},
		CheckPlan: func(ctx context.Context, plan planner.Snapshot) error {
			for _, step := range plan.Execution.Steps {
				key := dispatch.Binding{Provider: step.Binding.ProviderImplementation, Executor: step.Binding.ExecutorImplementation, Digest: step.Binding.ContractDigest}
				if step.Capability == capability.HTTPLoadRef {
					if err := checkLoadInput(ctx, index, plan.Execution.ProjectID, step); err != nil {
						if errors.Is(err, runtime.ErrUnsupportedPlan) {
							return errors.Join(err, &planner.RelationshipError{Step: step.ID, Field: "inputs.sample", Detail: "original load dataset unavailable or changed"})
						}
						return err
					}
				}
				if bindings[key].Start == nil {
					return errors.Join(runtime.ErrUnsupportedPlan, &planner.RelationshipError{Step: step.ID, Field: "provider", Detail: "original start binding unavailable"})
				}
			}
			return bootstrap.ValidateTrafficPlan(ctx, dir, *preview, index, plan)
		},
		ReportError: func(err error) {
			slog.Error("execution remains isolated for reconciliation", "error", err)
		}}
	// No dispatch or site approval is inferred from static deployment data.
	handoff, err := bootstrap.NewResetHandoff(runs, *preview)
	if err != nil {
		cancel()
		bodies.Close()
		return nil, nil, nil, err
	}
	service.Resets = &runtime.ResetStage{Store: runs, Lifecycle: lifecycle, Index: index, Handoff: handoff}
	reconciler := runtime.TrafficRecovery{Resets: service.Resets, Plans: service.Plans, Store: runs, Dispatch: service.Dispatch, Lifecycle: lifecycle}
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
		if err != nil {
			slog.Warn("original traffic execution requires further reconciliation", "error", err)
		}
		verify, cancel := context.WithTimeout(ctx, 5*time.Second)
		recovery.pending, recovery.err = gate.Refresh(verify, runs)
		cancel()
	}
	var remoteRecoveryDone chan struct{}
	if preview.Harness != nil && recovery.err == nil && len(recovery.pending) > 0 {
		remoteRecoveryDone = make(chan struct{})
		go func() {
			defer close(remoteRecoveryDone)
			reconciler.WatchKnownHarness(ctx, recovery.pending, runs, gate)
		}()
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
	open := func(ctx context.Context, indexed persistence.IndexedArtifact) (io.ReadCloser, error) {
		return lifecycle.Open(ctx, indexed.Ref)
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
		if remoteRecoveryDone != nil {
			<-remoteRecoveryDone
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
	recording, err := bootstrap.RecordingBinding(directory, preview)
	if err != nil {
		return nil, err
	}
	replay, err := bootstrap.ReplayBinding(directory, preview)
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
	bindings[recording] = dispatch.ProviderBinding{Start: recorder, Control: recorder, OutageStop: recorder}
	bindings[replay] = dispatch.ProviderBinding{Start: replayer, Control: replayer, OutageStop: replayer}
	return native, nil
}
