package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// Reproduce the old wire format independently of the candidate's digest code.
// Create another immutable snapshot. Neither plans nor attempts are patched.
func priorOrderPlan(t *testing.T, plans persistence.Plans, ref planner.PlanRef, index int, task any) planner.Snapshot {
	t.Helper()
	plan, err := plans.Find(t.Context(), ref.ID)
	proxyOK(t, err)
	b := &plan.Execution.Steps[index].Binding
	target, err := json.Marshal(task)
	proxyOK(t, err)
	wire, err := json.Marshal(struct {
		Provider, Executor      contract.Ref
		ProviderRef             contract.Ref
		Operations              []contract.Action
		ToolDigest, AddonDigest string
	}{b.ProviderImplementation, b.ExecutorImplementation, b.Provider, []contract.Action{"inspect", "stop", "start"}, fmt.Sprintf("%x", sha256.Sum256(target)), ""})
	proxyOK(t, err)
	b.ContractDigest = fmt.Sprintf("%x", sha256.Sum256(wire))
	plan.ID = strings.Repeat("d", 32)
	plan.Digest, err = planner.ExecutionDigest(plan.Execution)
	proxyOK(t, err)
	if plan.Digest == ref.Digest {
		t.Fatal("expected a distinct legacy snapshot")
	}
	proxyOK(t, plans.Create(t.Context(), plan))
	return plan
}
