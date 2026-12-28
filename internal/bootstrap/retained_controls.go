package bootstrap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// RetainedControls is built once from the startup ledger. It never authorizes
// calls: the Dispatcher must still check the pending request and original handle.
type RetainedControls struct {
	byTool map[contract.Ref]map[dispatch.Binding]planner.ExecutionBinding
}

func PendingControls(runs []contract.RecoveryRun) RetainedControls {
	result := make(map[contract.Ref]map[dispatch.Binding]planner.ExecutionBinding)
	for _, run := range runs {
		for _, a := range run.Attempts {
			if a.OperationType != "start" || !a.StartRecorded || a.NotDispatched || a.IdentityConflict || run.RunID == "" || a.RunID != run.RunID || a.StepKey == "" || a.AttemptID == "" || a.OperationID == "" {
				continue
			}
			var b planner.ExecutionBinding
			if json.Unmarshal(a.Binding, &b) != nil || !b.Provider.Valid() || b.ProviderImplementation != a.Provider || b.ExecutorImplementation != a.Executor || b.ContractDigest != a.BindingDigest || a.BindingDigest == "" {
				continue
			}
			if result[b.Provider] == nil {
				result[b.Provider] = make(map[dispatch.Binding]planner.ExecutionBinding)
			}
			key := dispatch.Binding{Provider: a.Provider, Executor: a.Executor, Digest: a.BindingDigest}
			result[b.Provider][key] = b
		}
	}
	return RetainedControls{byTool: result}
}

func routeDigest(route any) (string, error) {
	data, err := json.Marshal(route)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

// Old releases serialized operations in YAML order. Only the order may
// differ. Check the exact stored digest against permutations of the current
// validated action set (five possible actions, at most 120 arrangements).
func originalOrder(key dispatch.Binding, decl contract.Provider, tool, addon string) bool {
	if key.Provider != (contract.Ref{ID: decl.Spec.Implementation, Version: "v1"}) || key.Executor != (contract.Ref{ID: decl.Spec.Executor, Version: "v1"}) {
		return false
	}
	actions := slices.Clone(decl.Spec.Operations)
	if len(actions) < 2 || len(actions) > 5 {
		return false
	}
	var visit func(int) bool
	visit = func(i int) bool {
		if i == len(actions) {
			digest, err := digestWithOrder(key.Provider, key.Executor, decl.Metadata, actions, tool, addon)
			return err == nil && digest == key.Digest
		}
		for n := i; n < len(actions); n++ {
			actions[i], actions[n] = actions[n], actions[i]
			if visit(i + 1) {
				return true
			}
			actions[i], actions[n] = actions[n], actions[i]
		}
		return false
	}
	return visit(0)
}

// Remote returns exact historical bindings for this registered endpoint.
// The target comes exclusively from the current validated server settings.
func (h RetainedControls) Remote(decl contract.Provider, current planner.ExecutionBinding, route any) []planner.ExecutionBinding {
	var result []planner.ExecutionBinding
	for key, prior := range h.byTool[decl.Metadata] {
		if current.ContractDigest == key.Digest {
			continue
		}
		expected := current
		expected.ContractDigest = key.Digest
		if !reflect.DeepEqual(expected, prior) {
			continue
		}
		digest, err := routeDigest(route)
		if err == nil && originalOrder(key, decl, digest, "") {
			result = append(result, prior)
		}
	}
	return result
}

// RetainProcesses can only reuse an installed controller with the identical
// executable, addon and workload identity. Never copy a Starter to an old key.
func (h RetainedControls) RetainProcesses(dir *catalog.Catalog, live map[dispatch.Binding]dispatch.ProviderBinding) {
	for ref, group := range h.byTool {
		decl, ok := dir.Provider(ref)
		if !ok || decl.Spec.Executor != capability.NativeExecutor {
			continue
		}
		for key, b := range group {
			if _, exists := live[key]; exists || b.RemoteIdentity != nil || b.ToolArtifactSHA256 == "" {
				continue
			}
			addon := b.SupportArtifactSHA256
			switch b.ExecutionMode {
			case "process":
			case "docker", "k8s":
				if b.EnvironmentSHA256 == "" {
					continue
				}
				addon += b.EnvironmentSHA256
			default:
				continue
			}
			current, err := processBinding(decl, b.ToolArtifactSHA256, addon)
			if err != nil {
				continue
			}
			controller := live[current].Control
			if controller != nil && originalOrder(key, decl, b.ToolArtifactSHA256, addon) {
				live[key] = dispatch.ProviderBinding{Control: controller}
			}
		}
	}
}
