package bootstrap

import (
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestIndependentResetRegistration(t *testing.T) {
	r := contract.ResetRoute{Enabled: true, Origin: "https://tasks.example", VerifierOrigin: "https://checks.example",
		CredentialEnv: "PG_RESET_TOKEN_TASK", VerifierCredentialEnv: "PG_RESET_TOKEN_SITE",
		Provider: contract.Ref{ID: "http-reset", Version: "v1"}, Executor: contract.Ref{ID: "task-http", Version: "v1"}}
	if !registeredReset(&r) || registeredReset(nil) {
		t.Fatal("registration")
	}
	for _, change := range []func(*contract.ResetRoute){
		func(x *contract.ResetRoute) { x.Enabled = false },
		func(x *contract.ResetRoute) { x.Provider.Version = "other" },
		func(x *contract.ResetRoute) { x.Executor.ID = "native" },
		func(x *contract.ResetRoute) { x.VerifierOrigin = "https://TASKS.example.:443" },
		func(x *contract.ResetRoute) { x.VerifierCredentialEnv = x.CredentialEnv },
		func(x *contract.ResetRoute) { x.CredentialEnv = "PATH" },
		func(x *contract.ResetRoute) { x.Origin = "http://tasks.example" },
		func(x *contract.ResetRoute) { x.Origin = "http://127.0.0.1." },
		func(x *contract.ResetRoute) { x.Origin = "https://tasks.example/other" },
		func(x *contract.ResetRoute) { x.Origin = "https://tasks.example:65536" },
		func(x *contract.ResetRoute) {
			x.Origin = "http://[::1]"
			x.VerifierOrigin = "http://[0:0:0:0:0:0:0:1]:80"
		},
	} {
		x := r
		change(&x)
		if registeredReset(&x) {
			t.Errorf("invalid route accepted %+v", x)
		}
	}
	t.Setenv(r.CredentialEnv, "test-task")
	t.Setenv(r.VerifierCredentialEnv, "test-site")
	p := &planner.ResetPlan{Route: &r, ExpectedMount: &contract.ResetBaseline{RootUUID: "original", MountStatus: "root_lvm"}}
	if !usableReset(p) {
		t.Fatal("valid approval not available")
	}
	t.Setenv(r.VerifierCredentialEnv, "test\x01")
	if usableReset(p) {
		t.Fatal("invalid credential enabled reset")
	}
}
