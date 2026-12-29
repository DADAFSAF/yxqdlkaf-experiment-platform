package bootstrap

import (
	"context"
	"errors"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestToolPolicyBlocksBeforeResolution(t *testing.T) {
	d := recordingDeployment{}
	step := scenario.Step{Capability: capability.HTTPLoadRef}
	for _, test := range []struct{ implementation, executor string }{
		{"pgbench", capability.NativeExecutor},
		{"pandas", capability.NativeExecutor},
		{capability.MitmdumpImplementation, capability.NativeExecutor},
		{capability.K6Implementation, capability.ProxyExecutor},
	} {
		var provider contract.Provider
		provider.Spec.Implementation = test.implementation
		provider.Spec.Executor = test.executor
		_, err := d.resolve(t.Context(), step, provider)
		var field *scenario.FieldError
		if !errors.As(err, &field) || field.Field != "provider" {
			t.Errorf("expected provider rejection before accessing deployment for %+v, got %v", test, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.resolve(ctx, step, contract.Provider{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request: %v", err)
	}
}
