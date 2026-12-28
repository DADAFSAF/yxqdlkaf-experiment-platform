package bootstrap

import (
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
)

func alternateCatalog(t *testing.T, replace string) *catalog.Catalog {
	t.Helper()
	files := fstest.MapFS{}
	for _, folder := range []string{"capabilities", "providers"} {
		entries, err := os.ReadDir("../../catalog/" + folder)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			path := folder + "/" + e.Name()
			b, err := os.ReadFile("../../catalog/" + path)
			if err != nil {
				t.Fatal(err)
			}
			files[path] = &fstest.MapFile{Data: b}
			if folder == "providers" {
				alias := strings.Replace(string(b), "metadata: {id: ", "metadata: {id: other-", 1)
				if replace != "" && e.Name() == "duckdb-comparison-v1.yaml" {
					alias = strings.Replace(alias, "implementation: duckdb-comparison", replace, 1)
				}
				files[folder+"/other-"+e.Name()] = &fstest.MapFile{Data: []byte(alias)}
			}
		}
	}
	dir, err := catalog.Load(files, executionRegistry())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
func TestWrongToolDeclarationRejectedBeforePreview(t *testing.T) {
	dir := alternateCatalog(t, "implementation: k6")
	if _, err := ExecutionPolicies(dir); err == nil {
		t.Fatal("k6 cannot provide data comparison")
	}
}
func TestAdditionalGeneratorBindings(t *testing.T) {
	dir := alternateCatalog(t, "")
	p, ok := dir.Provider(contract.Ref{ID: "other-project-jsonl-generator", Version: "v1"})
	if !ok {
		t.Fatal("missing fixture")
	}
	want, err := processBinding(p, "python", "script")
	if err != nil {
		t.Fatal(err)
	}
	got, err := GeneratorBindings(dir, "python", "script")
	if err != nil || len(got) != 2 || !slices.Contains(got, want) {
		t.Fatal("alternative generator not routed", err)
	}
}

func TestAllProcessDeclarationsKeepDistinctBindings(t *testing.T) {
	dir := alternateCatalog(t, "")
	if _, err := ExecutionPolicies(dir); err != nil {
		t.Fatal(err)
	}
	settings := config.PreviewSettings{RecordingToolSHA256: "tool"}
	for name, build := range map[string]func() ([]dispatch.Binding, error){
		"record":   func() ([]dispatch.Binding, error) { return RecordingBindings(dir, settings) },
		"replay":   func() ([]dispatch.Binding, error) { return ReplayBindings(dir, settings) },
		"generate": func() ([]dispatch.Binding, error) { return GeneratorBindings(dir, "tool", "script") },
		"compare":  func() ([]dispatch.Binding, error) { return ComparisonBindings(dir, "tool") },
		"load":     func() ([]dispatch.Binding, error) { return LoadBindings(dir, "tool", "script") },
	} {
		t.Run(name, func(t *testing.T) {
			keys, err := build()
			if err != nil || len(keys) != 2 || keys[0].Digest == keys[1].Digest || keys[0].Provider != keys[1].Provider {
				t.Fatalf("invalid bindings: %v %v", keys, err)
			}
			tools := dir.ProvidersImplementing(keys[0].Provider.ID)
			tools[0].Spec.Operations[0] = "corrupted"
			again, err := build()
			if err != nil || !slices.Equal(again, keys) {
				t.Fatal("catalog mutated through public copy")
			}
		})
	}
}

// Change only the order of operations, then change the actual control surface.
func TestReorderedProviderOperations(t *testing.T) {
	dir, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[contract.Ref]bool{}
	for _, c := range dir.Search(catalog.Query{}) {
		for _, p := range dir.ProvidersFor(contract.Ref{ID: c.Metadata.ID, Version: c.Metadata.Version}) {
			if seen[p.Metadata] {
				continue
			}
			seen[p.Metadata] = true
			original, err := processBinding(p, "tool", "script")
			if err != nil {
				t.Fatal(err)
			}
			slices.Reverse(p.Spec.Operations)
			got, err := processBinding(p, "tool", "script")
			if err != nil || got != original {
				t.Errorf("%v changed on reorder: %v", p.Metadata, err)
			}
			p.Spec.Operations = p.Spec.Operations[1:]
			changed, err := processBinding(p, "tool", "script")
			if err != nil || changed == original {
				t.Errorf("%v lost operation undetected: %v", p.Metadata, err)
			}
		}
	}
	if len(seen) == 0 {
		t.Fatal("no registered tools exercised")
	}
}
