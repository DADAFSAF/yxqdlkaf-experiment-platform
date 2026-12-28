package bootstrap

import (
	"strings"
	"testing"
	"testing/fstest"

	files "github.com/DADAFSAF/yxqdlkaf-experiment-platform/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
)

func TestToolLifecycle(t *testing.T) {
	for _, pair := range [][2]string{{"http-record", "mitmdump"}, {"http-replay", "mitmdump-replay"}} {
		t.Run(pair[0], func(t *testing.T) {
			src := fstest.MapFS{}
			capPath, toolPath := "capabilities/"+pair[0]+"-v1.yaml", "providers/"+pair[1]+"-v1.yaml"
			for _, p := range []string{capPath, toolPath} {
				b, err := files.Declarations.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				src[p] = &fstest.MapFile{Data: b}
			}
			src[toolPath].Data = []byte(strings.Replace(string(src[toolPath].Data), "inspect, ", "", 1))
			if _, err := catalog.Load(src, executionRegistry()); err == nil || !strings.Contains(err.Error(), "missing inspect") {
				t.Errorf("tool without inspection: %v", err)
			}
			// Editing both declarations cannot remove an operation needed by Runtime.
			src[capPath].Data = []byte(strings.Replace(string(src[capPath].Data), "inspect, ", "", 1))
			dir, err := catalog.Load(src, executionRegistry())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ExecutionPolicies(dir); err == nil || !strings.Contains(err.Error(), "inspect") {
				t.Errorf("runtime operation not guarded: %v", err)
			}
		})
	}
}
