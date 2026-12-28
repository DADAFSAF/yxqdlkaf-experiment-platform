package contract

// Reserved identities stay readable in immutable history. No version of these
// names can be registered again or used to admit new work.
const (
	RetiredHarnessTask     = "agent.harness.task"
	RetiredHarnessProvider = "harness-task"
	RetiredHarnessExecutor = "harness-http"
)

func RetiredCapability(id string) bool {
	return id == "infra.middleware.preflight" || id == "infra.middleware.deploy" || id == RetiredHarnessTask
}

func RetiredProvider(id string) bool {
	return id == "infra-machine-reset" || id == MiddlewareProvider || id == RetiredHarnessProvider
}

func RetiredExecutor(id string) bool {
	return id == "infra-http" || id == RetiredHarnessExecutor
}
