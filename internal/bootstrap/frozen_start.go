package bootstrap

import (
	"context"
	"encoding/json"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

// StartGuard checks only new starts against the same immutable catalog used
// at admission. Original control operations retain their own ledger validator.
func StartGuard(directory *catalog.Catalog, ledger func(context.Context, contract.OperationIntent, contract.ExecutionCall) error) func(context.Context, contract.OperationIntent, contract.ExecutionCall) error {
	return func(ctx context.Context, intent contract.OperationIntent, audit contract.ExecutionCall) error {
		if directory == nil || ledger == nil || intent.Action != contract.ActionStart {
			return runtime.ErrUnsupportedPlan
		}
		var binding planner.ExecutionBinding
		if json.Unmarshal(intent.Binding, &binding) != nil || binding.ProviderImplementation != intent.Provider || binding.ExecutorImplementation != intent.Executor || binding.ContractDigest != intent.BindingDigest {
			return runtime.ErrUnsupportedPlan
		}
		declaration, ok := directory.Provider(binding.Provider)
		if audit.Tool != binding.Provider || !ok || declaration.Spec.StartupDisabledReason != "" || declaration.Spec.Implementation != intent.Provider.ID || declaration.Spec.Executor != intent.Executor.ID {
			return runtime.ErrUnsupportedPlan
		}
		return ledger(ctx, intent, audit)
	}
}
