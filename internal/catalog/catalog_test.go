package catalog

import (
	"io/fs"
	"os"

	"strings"
	"testing"
	"testing/fstest"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

const (
	recordFile = "capabilities/http-record-v1.yaml"
	toolFile   = "providers/mitmdump-v1.yaml"
)

func testRegistry() Registry {
	return Registry{
		Adapters:  []string{"http-traffic-record"},
		Providers: []string{"mitmdump"},
		Executors: []string{"local-process"},
		DataTypes: []contract.Ref{{ID: "http-capture", Version: "v1"}},
	}
}

func testFiles(t *testing.T) fstest.MapFS {
	t.Helper()
	files := make(fstest.MapFS)
	for _, filename := range []string{recordFile, toolFile} {
		body, err := fs.ReadFile(os.DirFS("../../catalog"), filename)
		if err != nil {
			t.Fatal(err)
		}
		files[filename] = &fstest.MapFile{Data: body}
	}
	return files
}

func TestLoadAndSearch(t *testing.T) {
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

	matches := catalog.Search(Query{Category: "traffic", Tags: []string{"http"}, Text: "录制"})
	if len(matches) != 2 || matches[0].Metadata.Version != "v1" || matches[1].Metadata.Version != "v2" {
		t.Fatalf("unexpected search results: %+v", matches)
	}
	if other := catalog.Search(Query{Category: "load", Tags: []string{"http"}}); len(other) != 0 {
		t.Fatalf("category returned other capabilities: %+v", other)
	}
	matches[0].Spec.Parameters["durationSeconds"] = contract.Parameter{Default: 1}
	matches[0].Metadata.Tags[0] = "changed"
	record, ok := catalog.Capability(contract.Ref{ID: "traffic.http.record", Version: "v1"})
	if !ok || record.Spec.TargetKind != "http-endpoint" || record.Spec.Parameters["durationSeconds"].Default != 300 ||
		len(record.Spec.Outputs) != 1 || record.Spec.Outputs[0].Type != "http-capture" || record.Metadata.Tags[0] != "http" {
		t.Fatalf("unexpected v1 capability: %+v", record)
	}
	provider, ok := catalog.Provider(contract.Ref{ID: "mitmdump", Version: "v2"})
	if !ok || provider.Spec.StartupDisabledReason == "" || provider.Spec.Executor != "local-process" {
		t.Fatalf("unexpected v2 binding: %+v", provider)
	}
}

func TestInvalidDeclarations(t *testing.T) {
	tests := []struct{ name, path, old, new, want string }{
		{"unknown key", recordFile, "adapter:", "command:", "field command not found"},
		{"duplicate key", recordFile, "category: traffic", "category: traffic\n  category: other", "already defined"},
		{"missing target", recordFile, "targetKind: http-endpoint", "targetKind: ''", "spec.targetKind"},
		{"zero duration", recordFile, "default: 300", "default: 0", "spec.parameters.durationSeconds.default"},
		{"unknown output", recordFile, "type: http-capture", "type: missing", "spec.outputs[0].type"},
		{"unknown implementation", toolFile, "implementation: mitmdump", "implementation: missing", "spec.implementation"},
		{"unknown executor", toolFile, "executor: local-process", "executor: missing", "spec.executor"},
		{"missing adapter", recordFile, "adapter: http-traffic-record", "adapter: missing", "spec.adapter"},
		{"missing stop", toolFile, "start, inspect, stop, collect", "start, inspect, collect", "missing stop"},
		{"unknown capability", toolFile, "traffic.http.record", "missing", "spec.supports[0]"},
		{"wrong default", recordFile, "defaultProvider: {id: mitmdump, version: v1}", "defaultProvider: {id: mitmdump, version: v2}", "spec.defaultProvider"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := testFiles(t)
			body := string(source[test.path].Data)
			if !strings.Contains(body, test.old) {
				t.Fatal("invalid test fixture")
			}
			source[test.path].Data = []byte(strings.Replace(body, test.old, test.new, 1))
			if _, err := Load(source, testRegistry()); err == nil || !strings.Contains(err.Error(), test.path) || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %s and %s in error, got %v", test.path, test.want, err)
			}
		})
	}
	t.Run("duplicate declaration", func(t *testing.T) {
		source := testFiles(t)
		source["capabilities/duplicate.yaml"] = source[recordFile]
		if _, err := Load(source, testRegistry()); err == nil || !strings.Contains(err.Error(), "duplicate traffic.http.record@v1") {
			t.Fatalf("expected duplicate declaration error, got %v", err)
		}
	})
}
