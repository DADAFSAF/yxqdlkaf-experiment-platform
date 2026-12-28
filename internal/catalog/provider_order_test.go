package catalog

import (
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

func TestProviderDeclarationOrder(t *testing.T) {
	source := testFiles(t)
	version1 := string(source[recordFile].Data)
	version2 := strings.ReplaceAll(version1, "  version: v1", "  version: v2")
	version2 = strings.Replace(version2, "defaultProvider: {id: mitmdump, version: v1}", "defaultProvider: {id: mitmdump, version: v2}", 1)
	source["capabilities/first.yaml"] = &fstest.MapFile{Data: []byte(version2)}
	provider2 := strings.ReplaceAll(string(source[toolFile].Data), "version: v1", "version: v2")
	provider2 += "  startupDisabledReason: old path retained\n"
	source["providers/first.yaml"] = &fstest.MapFile{Data: []byte(provider2)}

	catalog, err := Load(source, testRegistry())
	if err != nil {
		t.Fatal(err)
	}

	for _, pair := range [][2]string{{recordFile, "capabilities/first.yaml"}, {toolFile, "providers/first.yaml"}} {
		source[pair[0]], source[pair[1]] = source[pair[1]], source[pair[0]]
	}
	reversed, err := Load(source, testRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(catalog.Search(Query{}), reversed.Search(Query{})) || !reflect.DeepEqual(catalog.ProvidersImplementing("mitmdump"), reversed.ProvidersImplementing("mitmdump")) {
		t.Fatal("file order changed catalog result")
	}
	for _, version := range []string{"v1", "v2"} {
		ref := contract.Ref{ID: "traffic.http.record", Version: version}
		providers := catalog.ProvidersFor(ref)
		if len(providers) != 1 || providers[0].Metadata.Version != version || !reflect.DeepEqual(providers, reversed.ProvidersFor(ref)) {
			t.Fatal("file order changed supported providers", providers)
		}
	}
	source[recordFile].Data = []byte(strings.Replace(version2, "defaultProvider: {id: mitmdump, version: v2}", "defaultProvider: {id: mitmdump, version: v1}", 1))
	if _, err := Load(source, testRegistry()); err == nil || !strings.Contains(err.Error(), recordFile) || !strings.Contains(err.Error(), "mitmdump@v1 does not support traffic.http.record@v2") {
		t.Fatal("wrong version diagnostic", err)
	}
}

func TestProviderOnlyExtension(t *testing.T) {
	source := testFiles(t)
	load := func() *Catalog {
		t.Helper()
		c, err := Load(source, testRegistry())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	initial := load()
	ref := contract.Ref{ID: "traffic.http.record", Version: "v1"}
	original, ok := initial.Capability(ref)
	if !ok || original.Spec.DefaultProvider == nil || len(initial.ProvidersFor(ref)) != 1 {
		t.Fatal("expected one default provider")
	}
	const file = "providers/alternate.yaml"
	alias := strings.Replace(string(source[toolFile].Data), "id: mitmdump, version: v1", "id: alternate, version: v2", 1)
	source[file] = &fstest.MapFile{Data: []byte(alias)}
	updated := load()
	current, ok := updated.Capability(ref)
	if !ok || !reflect.DeepEqual(original, current) || len(initial.ProvidersFor(ref)) != 1 {
		t.Fatal("tool registration changed capability or previous snapshot")
	}
	tools := updated.ProvidersFor(ref)
	if len(tools) != 2 || tools[0].Metadata != (contract.Ref{ID: "alternate", Version: "v2"}) || tools[1].Metadata != *original.Spec.DefaultProvider {
		t.Fatalf("wrong candidates or default: %+v", tools)
	}
	for _, test := range []struct{ field, old, value string }{
		{"spec.supports", "traffic.http.record, version: v1", "traffic.http.record, version: v9"},
		{"spec.implementation", "implementation: mitmdump", "implementation: missing"},
	} {
		source[file].Data = []byte(strings.Replace(alias, test.old, test.value, 1))
		if _, err := Load(source, testRegistry()); err == nil || !strings.Contains(err.Error(), file) || !strings.Contains(err.Error(), test.field) {
			t.Fatalf("expected rejection at %s %s, got %v", file, test.field, err)
		}
	}
}
