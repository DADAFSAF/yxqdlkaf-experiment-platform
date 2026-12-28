package transport

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
	"go.yaml.in/yaml/v3"
)

type apiSnapshot struct {
	Paths map[string]map[string]struct {
		ID        string                   `yaml:"operationId"`
		Body      *struct{ Required bool } `yaml:"requestBody"`
		Responses map[string]any
	}
	Components struct {
		Schemas map[string]struct {
			Properties map[string]any
			Required   []string
		}
	}
}

// V3 uses literal ServeMux patterns except for the project file collections.
// Check those against the real registrations without opening a database.
func TestOpenAPISnapshot(t *testing.T) {
	data, err := os.ReadFile("../../contracts/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec apiSnapshot
	if err = yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	routes := map[string]bool{}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	samples := http.NewServeMux()
	RegisterSamples(samples, persistence.ArtifactIndex{}, nil, nil, nil)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || len(c.Args) == 0 {
				return true
			}
			lit, ok := c.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			value, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			switch fun := c.Fun.(type) {
			case *ast.SelectorExpr:
				if (fun.Sel.Name == "HandleFunc" || fun.Sel.Name == "Handle") && strings.Contains(value, " /api/v3/") {
					routes[value] = true
				}
			case *ast.Ident:
				if name == "samples.go" && fun.Name == "register" {
					for _, op := range []string{"GET /api/v3/" + value, "POST /api/v3/" + value, "GET /api/v3/" + value + "/file/versions/1"} {
						method, url, _ := strings.Cut(op, " ")
						_, pattern := samples.Handler(httptest.NewRequest(method, url, nil))
						if pattern != "" {
							routes[pattern] = true
						}
					}
				}
			}
			return true
		})
	}
	ids := map[string]bool{}
	for path, item := range spec.Paths {
		for method, op := range item {
			key := strings.ToUpper(method) + " /api/v3" + path
			if !routes[key] || op.ID == "" || ids[op.ID] || len(op.Responses) == 0 {
				t.Errorf("unknown or incomplete operation %s %q", key, op.ID)
			}
			if method == "post" && (op.Body == nil || !op.Body.Required) {
				t.Errorf("missing body: %s", key)
			}
			ids[op.ID] = true
			delete(routes, key)
		}
	}
	for missing := range routes {
		t.Errorf("missing OpenAPI operation: %s", missing)
	}
	t.Logf("checked %d operations", len(ids))
	field, ok := reflect.TypeOf(eventView{}).FieldByName("Missing")
	if !ok {
		t.Fatal("missing observation window projection")
	}
	for name, value := range map[string]any{
		"PlanBinding":   displayedBinding{},
		"CounterWindow": reflect.Zero(field.Type.Elem()).Interface(),
		"RunEvent":      eventView{}, "StepBasis": persistence.StepBasis{}, "Scenario": scenario.Definition{}, "Step": scenario.Step{}, "Run": persistence.RunSnapshot{},
		"Submission": persistence.Submission{}, "Reconcile": persistence.ReviewRequest{}, "Reconciled": persistence.ReviewResult{},
		"Cancellation": persistence.Cancellation{}, "Cancelled": persistence.CancelResult{}, "Reevaluate": evaluation.Reassessment{},
		"Evaluation": persistence.EvaluationView{}, "Draft": retrospective.Draft{}, "Baseline": persistence.BaselineRef{}, "Asset": artifactEvidenceView{},
	} {
		props := spec.Components.Schemas[name].Properties
		typ := reflect.TypeOf(value)
		expected := 0
		for i := 0; i < typ.NumField(); i++ {
			key, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			if key == "-" {
				continue
			}
			expected++
			if _, ok := props[key]; !ok {
				t.Errorf("%s missing field %q", name, key)
			}
		}
		if name == "Run" {
			expected++
			if props["event_stream_version"] == nil {
				t.Error("missing event stream version")
			}
		}
		if len(props) != expected {
			t.Errorf("%s field count differs from %s", name, typ)
		}
	}
}

// A stored baseline, a freshly saved baseline and a read-only measurement
// all return the same statistics. The save request contains only a selector.
func TestBaselineResponseSchema(t *testing.T) {
	data, err := os.ReadFile("../../contracts/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec apiSnapshot
	if err = yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	for path, method := range map[string]string{
		"/baselines": "post", "/baselines/{id}": "get", "/runs/{id}/measurement": "get",
	} {
		resp, _ := spec.Paths[path][method].Responses["200"].(map[string]any)
		content, _ := resp["content"].(map[string]any)
		media, _ := content["application/json"].(map[string]any)
		schema, _ := media["schema"].(map[string]any)
		if schema["$ref"] != "#/components/schemas/Measurement" {
			t.Errorf("%s %s: expected complete measurement", method, path)
		}
	}
	s := spec.Components.Schemas["Measurement"]
	raw, err := json.Marshal(persistence.Baseline{})
	if err != nil {
		t.Fatal(err)
	}
	var always map[string]json.RawMessage
	if err = json.Unmarshal(raw, &always); err != nil {
		t.Fatal(err)
	}
	if len(s.Required) != len(always) || s.Properties["window"] == nil {
		t.Errorf("incorrect measurement fields: %v", s.Required)
	}
	for field := range always {
		if !slices.Contains(s.Required, field) || s.Properties[field] == nil {
			t.Errorf("measurement must include %s", field)
		}
	}
}

func TestPreviewBindingSchema(t *testing.T) {
	data, err := os.ReadFile("../../contracts/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec apiSnapshot
	if err := yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	schemas := spec.Components.Schemas
	bindings, _ := schemas["Plan"].Properties["bindings"].(map[string]any)
	items, _ := bindings["items"].(map[string]any)
	binding := schemas["PlanBinding"]
	provider, _ := binding.Properties["provider"].(map[string]any)
	if items["$ref"] != "#/components/schemas/PlanBinding" || provider["$ref"] != "#/components/schemas/Ref" {
		t.Fatal("plan must reference a binding with an exact tool reference")
	}
	slices.Sort(binding.Required)
	if !slices.Equal(binding.Required, []string{"basis", "provider", "step_key"}) {
		t.Fatalf("unexpected required binding fields: %v", binding.Required)
	}
	basis, _ := binding.Properties["basis"].(map[string]any)
	values, _ := basis["enum"].([]any)
	steps, _ := schemas["Plan"].Properties["steps"].(map[string]any)
	step, _ := steps["items"].(map[string]any)
	props, _ := step["properties"].(map[string]any)
	saved, _ := props["basis"].(map[string]any)
	required, _ := step["required"].([]any)
	if !reflect.DeepEqual(saved["enum"], values) || slices.Contains(required, any("basis")) || !reflect.DeepEqual(props["provider"], provider) {
		t.Fatalf("saved tool and optional selection basis must agree with preview: %+v", step)
	}
	want := []planner.SelectionBasis{planner.ExplicitProvider, planner.DefaultProvider, planner.UniqueProvider}
	if len(values) != len(want) {
		t.Fatalf("unexpected selection bases: %v", values)
	}
	for _, v := range want {
		if !slices.Contains(values, any(string(v))) {
			t.Errorf("missing selection basis %q", v)
		}
	}
}
