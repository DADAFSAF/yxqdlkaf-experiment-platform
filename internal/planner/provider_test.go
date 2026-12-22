package planner

import (
	"errors"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestResolveProvider(t *testing.T) {
	const capabilityPath = "capabilities/http-record-v1.yaml"
	const providerPath = "providers/mitmdump-v1.yaml"
	capability, err := os.ReadFile("../../catalog/" + capabilityPath)
	if err != nil {
		t.Fatal(err)
	}
	provider, err := os.ReadFile("../../catalog/" + providerPath)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{
		capabilityPath:             {Data: capability},
		providerPath:               {Data: provider},
		"providers/alternate.yaml": {Data: []byte(strings.Replace(string(provider), "id: mitmdump", "id: alternate", 1))},
	}
	registry := catalog.Registry{
		Adapters:  []string{"http-traffic-record"},
		Providers: []string{"mitmdump"},
		Executors: []string{"local-process"},
		DataTypes: []contract.Ref{{ID: "http-capture", Version: "v1"}},
	}
	readCatalog := func() *catalog.Catalog {
		result, err := catalog.Load(files, registry)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	step := scenario.Step{ID: "record", Capability: contract.Ref{ID: "traffic.http.record", Version: "v1"}}
	check := func(candidate contract.Provider) error {
		if candidate.Metadata.ID == "mitmdump" {
			return errors.New("requested output phase unavailable")
		}
		return nil
	}
	directory := readCatalog()
	_, err = ResolveProvider(directory, step, check)
	if err == nil || !strings.Contains(err.Error(), "mitmdump@v1 rejected") {
		t.Fatalf("ineligible default should not be replaced: %v", err)
	}
	step.Provider = contract.Ref{ID: "alternate", Version: "v1"}
	binding, err := ResolveProvider(directory, step, check)
	if err != nil || binding.Basis != ExplicitProvider || binding.Provider.Metadata != step.Provider {
		t.Fatalf("explicit provider: %+v, %v", binding, err)
	}

	step.Provider = contract.Ref{}
	files[capabilityPath] = &fstest.MapFile{Data: []byte(strings.Replace(string(capability), "  defaultProvider: {id: mitmdump, version: v1}\n", "", 1))}
	directory = readCatalog()
	binding, err = ResolveProvider(directory, step, check)
	if err != nil || binding.Basis != UniqueProvider || binding.Provider.Metadata.ID != "alternate" {
		t.Fatalf("unique eligible provider: %+v, %v", binding, err)
	}
	_, err = ResolveProvider(directory, step, func(contract.Provider) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "alternate@v1, mitmdump@v1") {
		t.Fatalf("expected deterministic ambiguity diagnostic, got %v", err)
	}

	// Exercise the same binding path that will feed the frozen snapshot.
	definition := scenario.Definition{
		Ref:       scenario.Ref{ID: "validate-recording", Version: "v1"},
		ProjectID: "infra-project-123",
		Steps:     []scenario.Step{step},
	}
	slots := map[string]Output{"capture": {Availability: AfterExit}}
	prepared, err := PrepareBindings(directory, definition, func(_ scenario.Step, candidate contract.Provider) (map[string]Output, error) {
		if err := check(candidate); err != nil {
			return nil, err
		}
		return slots, nil
	})
	if err != nil || len(prepared) != 1 || prepared[0].Binding.Provider.Metadata.ID != "alternate" {
		t.Fatalf("prepare bindings: %+v, %v", prepared, err)
	}
	delete(slots, "capture")
	if prepared[0].Outputs["capture"].Availability != AfterExit {
		t.Fatalf("prepared outputs alias candidate output map: %+v", prepared[0].Outputs)
	}
}
