package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python/mitmdump"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// ReplaySampleCatalog checks indexed samples without reading their contents.
type ReplaySampleCatalog interface {
	HasReplaySample(ctx context.Context, ref contract.Ref, projectID string, maxBytes int64) (bool, error)
}

func (d recordingDeployment) resolveReplay(step scenario.Step, provider contract.Provider, target config.HTTPTarget) (planner.StepMaterial, error) {
	if provider.Spec.Implementation != capability.MitmdumpReplayImplementation || provider.Spec.Executor != capability.NativeExecutor {
		return planner.StepMaterial{}, errors.New("replay requires the registered mitmdump replay process binding")
	}
	draft, err := capability.BuildHTTPReplay(step, target.URL)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	body, err := json.Marshal(draft)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	providerImplementation := contract.Ref{ID: provider.Spec.Implementation, Version: "v1"}
	executorImplementation := contract.Ref{ID: provider.Spec.Executor, Version: "v1"}
	_, addonDigest, err := mitmdump.Replay()
	if err != nil {
		return planner.StepMaterial{}, err
	}
	digest, err := bindingDigest(providerImplementation, executorImplementation, provider, d.digest, addonDigest)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	return planner.StepMaterial{
		AdapterContract: contract.Ref{ID: capability.HTTPReplayAdapter, Version: "v1"},
		Limits:          map[string]int64{"max_sample_bytes": draft.MaxSampleBytes, "max_entries": int64(draft.MaxEntries)},
		Target:          targetIdentity(target.Registration),
		Binding: planner.ExecutionBinding{Provider: provider.Metadata, ProviderImplementation: providerImplementation,
			ExecutorImplementation: executorImplementation, ContractDigest: digest, ExecutionMode: "process",
			Location: d.location, ToolArtifactSHA256: d.digest, SupportArtifactSHA256: addonDigest},
		BudgetMS: int64(draft.MaxEntries)*int64(draft.TimeoutSeconds)*time.Second.Milliseconds() + processEndBudgetMS,
		Outputs:  map[string]planner.Output{"result": {Availability: planner.AfterExit, RequiredForSuccess: true}},
		Intent:   body,
	}, nil
}

func (d recordingDeployment) checkReplaySample(ctx context.Context, execution planner.Execution, step planner.ExecutionStep) error {
	sample := step.Inputs["sample"]
	if sample.Artifact != nil {
		if d.samples == nil {
			return errors.New("replay sample index unavailable")
		}
		available, err := d.samples.HasReplaySample(ctx, *sample.Artifact, execution.ProjectID, step.Limits["max_sample_bytes"])
		if err != nil {
			return err
		}
		if !available {
			return &planner.RelationshipError{Step: step.ID, Field: "inputs.sample", Detail: "sample version is unavailable for this project"}
		}
		return nil
	}
	for _, producer := range execution.Steps {
		if producer.ID == sample.Step && producer.Capability == (contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}) && sample.Output == "capture" {
			return nil
		}
	}
	return &planner.RelationshipError{Step: step.ID, Field: "inputs.sample", Detail: "sample must reference a recording capture output"}
}
