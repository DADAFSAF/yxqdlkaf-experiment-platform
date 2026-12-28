package main

import (
	"bytes"
	"errors"
	"io"
	"log/slog"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

func registerComparison(pool *executor.StartPool, native *executor.LocalProcesses, directory *catalog.Catalog,
	preview config.PreviewSettings, recording *config.RecordingExecutionSettings, lifecycle *artifact.Lifecycle,
	index persistence.ArtifactIndex, bindings map[dispatch.Binding]dispatch.ProviderBinding) (*executor.LocalProcesses, error) {
	settings := preview.Comparison
	cfg := settings.Execution
	if recording != nil && (recording.Workspace != cfg.Workspace || recording.CgroupRoot != cfg.CgroupRoot) ||
		preview.Load != nil && preview.Load.Execution != nil && (preview.Load.Execution.Workspace != cfg.Workspace || preview.Load.Execution.CgroupRoot != cfg.CgroupRoot) {
		return nil, errors.New("comparison must share the configured native workspace and cgroup")
	}
	size, assetErr := verifyExecutionAsset(cfg.Python, settings.ToolSHA256, 128<<20, io.Discard)
	cfg.Unavailable = cfg.Unavailable || assetErr != nil
	cfg.DisabledGenerators = make(map[string]bool)
	if cfg.Unavailable {
		slog.Warn("Python runtime unavailable, keeping original process controls only")
	}
	keys, err := bootstrap.ComparisonBindings(directory, settings.ToolSHA256)
	if err != nil {
		return nil, err
	}
	if native == nil {
		_, inspect, stop, err := preview.ProcessSlots.Limits()
		if err != nil {
			return nil, err
		}
		native, err = executor.NewLocalProcesses(pool, cfg.Workspace, cfg.CgroupRoot, inspect, stop)
		if err != nil {
			return nil, err
		}
	}
	python := provider.ComparisonStrategy{Libraries: cfg.Libraries, Python: cfg.Python, PythonHome: cfg.PythonHome, PackageDirectory: cfg.PackageDirectory,
		MaxExecutableBytes: size, MaxLogBytes: 65536, Artifacts: lifecycle, Uses: index}
	runner, err := provider.NewProcess(native, python)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		bindings[key] = processAccess(runner, !cfg.Unavailable)
	}
	registered := map[string]bool{}
	for _, target := range settings.Targets {
		digest := target.GeneratorSHA256
		if digest == "" || registered[digest] {
			continue
		}
		keys, err := bootstrap.GeneratorBindings(directory, settings.ToolSHA256, digest)
		if err != nil {
			return nil, err
		}
		registered[digest] = true
		var script bytes.Buffer
		if _, err := verifyExecutionAsset(cfg.Generators[digest], digest, 1<<20, &script); err != nil {
			cfg.DisabledGenerators[digest] = true
			slog.Warn("project generator unavailable, keeping original process controls only", "generator", digest)
		}
		runner, err := provider.NewProcess(native, provider.GeneratorStrategy{Python: python, Script: script.Bytes()})
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			bindings[key] = processAccess(runner, !cfg.Unavailable && !cfg.DisabledGenerators[digest])
		}
	}

	return native, nil
}

func processAccess(runner *provider.Process, enabled bool) dispatch.ProviderBinding {
	access := dispatch.ProviderBinding{Control: runner, OutageStop: runner}
	if enabled {
		access.Start = runner
	}
	return access
}
