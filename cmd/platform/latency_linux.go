package main

import (
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

// registerLatency installs only explicitly configured control channels.
// Routing a combined plan still requires a separate live-load admission gate.
func registerLatency(dir *catalog.Catalog, targets []config.LatencyTarget, bindings map[dispatch.Binding]dispatch.ProviderBinding) error {
	starts, err := executor.NewStartPool(1)
	if err != nil {
		return err
	}
	for _, t := range targets {
		if t.Control == nil {
			continue
		}
		p, ok := dir.Provider(contract.Ref{ID: capability.ToxiproxyImplementation, Version: "v1"})
		if !ok {
			return errors.New("missing latency provider declaration")
		}
		b, err := bootstrap.LatencyBinding(t, p)
		if err != nil {
			return err
		}
		tool, err := provider.NewToxiproxy(t, b, starts)
		if err != nil {
			return err
		}
		key := dispatch.Binding{Provider: b.ProviderImplementation, Executor: b.ExecutorImplementation, Digest: b.ContractDigest}
		if _, exists := bindings[key]; exists {
			return errors.New("duplicate latency binding")
		}
		bindings[key] = dispatch.ProviderBinding{Start: tool, Control: tool, OutageStop: tool}
	}
	return nil
}
