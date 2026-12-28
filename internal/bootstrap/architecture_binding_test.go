package bootstrap

import (
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// The same fixture runs against the archived Go sources and the candidate.
// Keep the V3 wire digests pinned independently of the current catalog defaults.
func TestArchitectureOriginalHandleDigest(t *testing.T) {
	for _, tc := range []struct {
		id, executor string
		actions      []contract.Action
		digest       string
	}{
		{"toxiproxy", "proxy-http", []contract.Action{"start", "inspect", "stop"}, "b97eae2d555ff5d7fe9903523d331c30b282016ee4b268947be275fb77b06909"},
		{"k6", "local-process", []contract.Action{"start", "inspect", "stop", "collect"}, "6fa5b3de19efbd201d81d48e20b18b3d2201e4d1ee707abe06557b90f80841e8"},
	} {
		p := contract.Provider{Metadata: contract.Ref{ID: tc.id, Version: "v1"}, Spec: contract.ProviderSpec{Implementation: tc.id, Executor: tc.executor, Operations: tc.actions}}
		got, err := processBinding(p, strings.Repeat("a", 64), "")
		if err != nil || got.Digest != tc.digest {
			t.Fatalf("%s original binding changed: %s %v", tc.id, got.Digest, err)
		}
	}
}
