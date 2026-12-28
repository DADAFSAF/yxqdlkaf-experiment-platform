package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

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
	cfg.Unavailable = err != nil
	// Keep controls for registered digests even if a file vanished since
	// admission. A broken script must not disable unrelated targets.
	scripts := make(map[string]string, len(cfg.Scripts))
	for digest, path := range cfg.Scripts {
		scripts[digest] = path
	}
	for _, target := range load.Targets {
		digest := target.Script.SHA256
		scripts[digest] = cfg.Scripts[digest]
	}
	// An explicit empty target list permits dataset staging on a fresh service.
	// Only a matching registered target can pass admission.
	var engine provider.ProcessExecutor = native
	env := ""
	if cfg.Workload != nil {
		engine, err = native.BindWorkload(*cfg.Workload)
		if err != nil {
			return nil, err
		}
		env = cfg.Workload.Digest()
	}
	cfg.DisabledScripts = make(map[string]bool)
	for digest, path := range scripts {
		loadKeys, err := bootstrap.LoadBindings(directory, load.ToolSHA256, digest+env)
		if err != nil {
			return nil, err
		}
		var script bytes.Buffer
		_, scriptErr := verifyExecutionAsset(path, digest, 1<<20, &script)
		if scriptErr != nil || !provider.K6ModulesLocal(script.Bytes()) {
			cfg.DisabledScripts[digest] = true
			script.Reset()
		}
		process, err := provider.NewK6Process(engine, provider.K6Assets{
			Executable: cfg.Executable, Version: load.ToolVersion, MaxExecutableBytes: size, MaxLogBytes: 65536,
			Script: script.Bytes(), Artifacts: lifecycle, Uses: index, MaxSampleBytes: bootstrap.LoadSampleLimit,
		})
		if err != nil {
			return nil, err
		}
		access := dispatch.ProviderBinding{Control: process, OutageStop: process}
		if !cfg.Unavailable && !cfg.DisabledScripts[digest] {
			access.Start = process
		}
		for _, key := range loadKeys {
			bindings[key] = access
		}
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
