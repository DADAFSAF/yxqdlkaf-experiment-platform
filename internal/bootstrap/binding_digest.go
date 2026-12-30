package bootstrap

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
)

// Operations are a set. Retain the wire order of published V3 bindings so
// reordering a declaration cannot strand an already running operation.
func bindingOperations(actions []contract.Action) []contract.Action {
	order := [...]contract.Action{contract.ActionStart, contract.ActionInspect, contract.ActionStop, contract.ActionCollect, contract.ActionCleanup}
	out := slices.Clone(actions)
	slices.SortFunc(out, func(a, b contract.Action) int {
		return cmp.Compare(slices.Index(order[:], a), slices.Index(order[:], b))
	})
	return out
}

func bindingDigest(provider, executor contract.Ref, declaration contract.Provider, tool, addon string) (string, error) {
	return digestWithOrder(provider, executor, declaration.Metadata, bindingOperations(declaration.Spec.Operations), tool, addon)
}

func digestWithOrder(provider, executor, ref contract.Ref, actions []contract.Action, tool, addon string) (string, error) {
	body, err := json.Marshal(struct {
		Provider, Executor contract.Ref
		ProviderRef        contract.Ref
		Operations         []contract.Action
		ToolDigest         string
		AddonDigest        string
	}{provider, executor, ref, actions, tool, addon})
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(body)
	return hex.EncodeToString(hash[:]), nil
}

func processBinding(declaration contract.Provider, tool, script string) (dispatch.Binding, error) {
	provider := contract.Ref{ID: declaration.Spec.Implementation, Version: "v1"}
	executor := contract.Ref{ID: declaration.Spec.Executor, Version: "v1"}
	digest, err := bindingDigest(provider, executor, declaration, tool, script)
	return dispatch.Binding{Provider: provider, Executor: executor, Digest: digest}, err
}
