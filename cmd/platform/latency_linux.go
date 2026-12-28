package main

import (
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

// registerLatency installs only explicitly configured control channels.
// Routing a combined plan still requires a separate live-load admission gate.
func registerLatency(dir *catalog.Catalog, targets []config.LatencyTarget, bindings map[dispatch.Binding]dispatch.ProviderBinding, history bootstrap.RetainedControls) error {
	starts, err := executor.NewStartPool(1)
	if err != nil {
		return err
	}
	providers := dir.ProvidersFor(capability.NetworkLatencyRef)
	for _, t := range targets {
		if t.Control == nil {
			continue
		}
		if len(providers) == 0 {
			return errors.New("missing latency provider declaration")
		}
		for _, p := range providers {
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
			for _, old := range history.Remote(p, b, t) {
				key.Digest = old.ContractDigest
				if _, exists := bindings[key]; exists {
					return errors.New("duplicate retained latency binding")
				}
				control, e := provider.NewToxiproxy(t, old, starts)
				if e != nil {
					return e
				}
				bindings[key] = dispatch.ProviderBinding{Control: control}
			}
		}
	}
	return nil
}
