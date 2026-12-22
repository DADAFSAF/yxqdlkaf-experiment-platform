package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

const loadSampleLimit = 100_000_000

func registerLoad(pool *executor.StartPool, native *executor.LocalProcesses, directory *catalog.Catalog, preview config.PreviewSettings, local *config.RecordingExecutionSettings, lifecycle *artifact.Lifecycle, index persistence.ArtifactIndex, bindings map[dispatch.Binding]dispatch.ProviderBinding) (*executor.LocalProcesses, error) {
	load := preview.Load
	cfg := load.Execution
	if local != nil && (local.Workspace != cfg.Workspace || local.CgroupRoot != cfg.CgroupRoot) {
		return nil, errors.New("local load and recording must share one process workspace and cgroup")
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
	size, err := verifyExecutionAsset(cfg.Executable, load.ToolSHA256, 256<<20, io.Discard)
	if err != nil {
		return nil, err
	}
	if len(cfg.Scripts) == 0 {
		return nil, errors.New("no registered k6 script")
	}
	for _, target := range load.Targets {
		if cfg.Scripts[target.Script.SHA256] == "" {
			return nil, errors.New("missing script for registered load target")
		}
	}
	// An explicit empty target list permits dataset staging on a fresh service.
	// Only a matching registered target can pass admission.
	for digest, path := range cfg.Scripts {
		key, err := bootstrap.LoadBinding(directory, load.ToolSHA256, digest)
		if err != nil {
			return nil, err
		}
		var script bytes.Buffer
		if _, err := verifyExecutionAsset(path, digest, 1<<20, &script); err != nil {
			return nil, err
		}
		process, err := provider.NewK6Process(native, provider.K6Assets{
			Executable: cfg.Executable, Version: load.ToolVersion, MaxExecutableBytes: size, MaxLogBytes: 65536,
			Script: script.Bytes(), Artifacts: lifecycle, Uses: index, MaxSampleBytes: loadSampleLimit,
		})
		if err != nil {
			return nil, err
		}
		bindings[key] = dispatch.ProviderBinding{Start: process, Control: process, OutageStop: process}
	}
	return native, nil
}

func verifyExecutionAsset(path, digest string, limit int64, dst io.Writer) (int64, error) {
	if !filepath.IsAbs(path) {
		return 0, errors.New("expected absolute deployment path for tool asset")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit {
		return 0, errors.New("invalid tool asset")
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(h, dst), io.LimitReader(f, limit+1))
	if err != nil || n != info.Size() || hex.EncodeToString(h.Sum(nil)) != digest {
		return 0, errors.New("tool asset differs from deployment digest")
	}
	return n, nil
}

func checkLoadInput(ctx context.Context, index persistence.ArtifactIndex, project string, step planner.ExecutionStep) error {
	var intent capability.HTTPLoadIntent
	if json.Unmarshal(step.Intent, &intent) != nil {
		return runtime.ErrUnsupportedPlan
	}
	rec, err := index.FindLifecycle(ctx, intent.Sample)
	if err != nil && !errors.Is(err, artifact.ErrNotIndexed) {
		return err
	}
	if err != nil || rec.State != artifact.Available || rec.ExpiredForNewUse || rec.ProjectID != project ||
		rec.Kind != (contract.Ref{ID: "load-dataset", Version: "v1"}) || rec.Body.SHA256 != intent.SampleSHA256 ||
		rec.Body.SizeBytes < 1 || rec.Body.SizeBytes > loadSampleLimit {
		return runtime.ErrUnsupportedPlan
	}
	return nil
}
