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

func registerHTTPTasks(dir *catalog.Catalog, tasks []config.HTTPTask, pool *executor.StartPool, bindings map[dispatch.Binding]dispatch.ProviderBinding, history bootstrap.RetainedControls) error {
	for _, t := range tasks {
		h, err := executor.NewTaskHTTP(t.Origin, pool, t.CredentialEnv, t.InstanceID)
		if err != nil {
			return err
		}
		p := provider.HTTPTask{Route: t, HTTP: h}
		for _, decl := range dir.ProvidersFor(capability.HTTPTaskRef) {
			b, err := bootstrap.TaskBinding(t, decl)
			if err != nil {
				return err
			}
			key := dispatch.Binding{Provider: b.ProviderImplementation, Executor: b.ExecutorImplementation, Digest: b.ContractDigest}
			if _, dup := bindings[key]; dup {
				return errors.New("duplicate HTTP task binding")
			}
			bindings[key] = dispatch.ProviderBinding{Start: p, Control: p, OutageStop: p}
			for _, old := range history.Remote(decl, b, t) {
				key.Digest = old.ContractDigest
				if _, dup := bindings[key]; dup {
					return errors.New("duplicate retained HTTP task binding")
				}
				bindings[key] = dispatch.ProviderBinding{Control: p}
			}
		}
	}
	return nil
}
