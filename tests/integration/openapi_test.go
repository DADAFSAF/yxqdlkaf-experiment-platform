package integration_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
	"go.yaml.in/yaml/v3"
)

// Verify the documented import on the current version independently of the
// recovery suite, which also compiles against releases predating step import.
func TestOpenAPIImportStepsExample(t *testing.T) {
	data, err := os.ReadFile("../../contracts/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Components struct {
			Schemas map[string]struct{ Example, Properties map[string]any }
		}
	}
	if err = yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	schema := spec.Components.Schemas["ImportSteps"]
	raw, err := json.Marshal(schema.Example)
	if err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var request scenario.StepImport
	if err = d.Decode(&request); err != nil {
		t.Fatal(err)
	}
	if !request.Source.Valid() || len(request.Include) != 1 || len(request.External) != 1 || request.External[0].Node == "" || request.External[0].Step == "" {
		t.Fatal("incomplete import example")
	}
	typ := reflect.TypeOf(request)
	if len(schema.Properties) != typ.NumField() {
		t.Fatal("import contract drift")
	}
	for key := range schema.Example {
		if schema.Properties[key] == nil {
			t.Errorf("undocumented request field %s", key)
		}
	}
}

func TestOpenAPIWriteExamples(t *testing.T) {
	data, err := os.ReadFile("../../contracts/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Components struct {
			Schemas map[string]struct{ Example map[string]any }
		}
		Paths map[string]struct {
			Post struct {
				Body struct {
					Content map[string]struct {
						Schema struct {
							Ref string `yaml:"$ref"`
						}
					}
				} `yaml:"requestBody"`
			}
		}
	}
	if err = yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	requests := map[string]any{
		"RetainArtifact": &struct {
			Ref      scenario.Ref  `json:"ref"`
			Project  string        `json:"project_id"`
			Run      string        `json:"run_id"`
			Evidence string        `json:"evidence_id"`
			Report   *scenario.Ref `json:"report"`
		}{},
		"Scenario": &scenario.Definition{},
		"Revise": &struct {
			Base string `json:"base_version"`
			scenario.Definition
		}{},
		"ImportSteps": &scenario.StepImport{},
		"Submission":  &persistence.Submission{},
		"Preview": &struct {
			ID      string                                `json:"scenario_id"`
			Version string                                `json:"scenario_version"`
			Params  map[string]map[string]json.RawMessage `json:"parameter_overrides"`
		}{},
		"Reconcile":    &persistence.ReviewRequest{},
		"Cancellation": &persistence.Cancellation{},
		"Reevaluate":   &evaluation.Reassessment{},
		"Baseline":     &persistence.BaselineRef{},
		"Draft":        &retrospective.Draft{},
	}
	for path, item := range spec.Paths {
		media, ok := item.Post.Body.Content["application/json"]
		if !ok {
			continue
		}
		name := strings.TrimPrefix(media.Schema.Ref, "#/components/schemas/")
		example := spec.Components.Schemas[name].Example
		if len(example) == 0 || requests[name] == nil {
			t.Fatalf("%s: missing example or decoder for %s", path, name)
		}
		body, err := json.Marshal(example)
		if err != nil {
			t.Fatal(err)
		}
		d := json.NewDecoder(bytes.NewReader(body))
		d.DisallowUnknownFields()
		if err = d.Decode(requests[name]); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		delete(requests, name)
	}
	if len(requests) != 0 {
		t.Fatalf("missing POST contracts: %v", requests)
	}
}
