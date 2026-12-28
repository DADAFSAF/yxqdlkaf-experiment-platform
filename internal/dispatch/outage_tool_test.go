package dispatch

import (
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestOutageStopRequiresOriginalTool(t *testing.T) {
	delivered := 0
	const raw = `{"provider":{"id":"tool-a","version":"v1"},"provider_implementation":{"id":"native-tool","version":"v1"}}`
	router, intent, call, original := outageFixture(t, raw, &delivered)
	if original.Call.Tool != (contract.Ref{ID: "tool-a", Version: "v1"}) {
		t.Fatalf("wrong launch identity: %+v", original.Call.Tool)
	}
	for _, tool := range []contract.Ref{{ID: "tool-b", Version: "v1"}, {ID: "tool-a", Version: "v2"}, {}} {
		forged := original
		forged.Call.Tool = tool
		if _, err := router.StopDuringOutage(t.Context(), call, intent, forged); err == nil || delivered != 0 {
			t.Fatalf("substituted tool reached controller: %+v", tool)
		}
	}
	if _, err := router.StopDuringOutage(t.Context(), call, intent, original); err != nil || delivered != 1 {
		t.Fatalf("matching original tool was not stopped: %v", err)
	}
}
