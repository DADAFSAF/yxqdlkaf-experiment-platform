package bootstrap

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

var recordingRef = contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}

var replayRef = contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}

// An extra declaration can reuse v1 only with the same wire contract. Metadata
// and the chosen default provider do not change the adapter's interpretation.
func recordingContract(dir *catalog.Catalog, ref contract.Ref) bool {
	return equivalentContract(dir, ref, recordingRef, capability.HTTPRecordAdapter)
}
func replayContract(dir *catalog.Catalog, ref contract.Ref) bool {
	return equivalentContract(dir, ref, replayRef, capability.HTTPReplayAdapter)
}
func equivalentContract(dir *catalog.Catalog, ref, canonical contract.Ref, adapter string) bool {
	if ref == canonical {
		return true
	}
	if dir == nil || ref.Version != "v1" {
		return false
	}
	base, found := dir.Capability(canonical)
	extra, ok := dir.Capability(ref)
	if !ok || !found || base.Spec.Adapter != adapter {
		return false
	}
	base.Spec.DefaultProvider = nil
	extra.Spec.DefaultProvider = nil
	return reflect.DeepEqual(base.Spec, extra.Spec)
}

// Compile once for both dispatch and startup reconciliation. A capability
// with no live/recovery policy must not become a runnable catalog entry.
func ExecutionPolicies(dir *catalog.Catalog) (runtime.StepPolicies, error) {
	bindings := map[contract.Ref]contract.Ref{}
	for _, c := range dir.Search(catalog.Query{}) {
		ref := contract.Ref{ID: c.Metadata.ID, Version: c.Metadata.Version}
		key := contract.Ref{ID: c.Spec.Adapter, Version: "v1"}
		a, ok := (recordingDeployment{directory: dir}).adapterFor(ref)
		if !ok || !a.complete() || (!runtime.OriginalStep(ref, key) && !recordingContract(dir, ref) && !replayContract(dir, ref)) {
			return runtime.StepPolicies{}, fmt.Errorf("no compatible adapter for %s@%s", ref.ID, ref.Version)
		}
		// Runtime always inspects the original operation on completion or recovery
		// and stops it on cancellation. Catalog.Load checks every supporting tool
		// against this capability's required actions.
		if !a.previewOnly {
			for _, action := range []contract.Action{contract.ActionStart, contract.ActionInspect, contract.ActionStop} {
				if !slices.Contains(c.Spec.RequiredActions, action) {
					return runtime.StepPolicies{}, fmt.Errorf("capability %s@%s: spec.requiredActions missing %s required by runtime", ref.ID, ref.Version, action)
				}
			}
		}
		for _, p := range dir.ProvidersFor(ref) {
			if contract.RetiredProvider(p.Metadata.ID) || contract.RetiredProvider(p.Spec.Implementation) || contract.RetiredExecutor(p.Spec.Executor) || p.Spec.Executor != a.executor || !slices.Contains(a.tools, p.Spec.Implementation) {
				return runtime.StepPolicies{}, fmt.Errorf("provider %s@%s cannot execute %s@%s via %s", p.Metadata.ID, p.Metadata.Version, ref.ID, ref.Version, p.Spec.Executor)
			}
		}
		bindings[ref] = key
	}
	return runtime.NewStepPolicies(bindings)
}
