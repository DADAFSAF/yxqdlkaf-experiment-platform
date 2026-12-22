package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type saveProbe struct {
	versionProbe
	writes int
	saved  scenario.Definition
}

func (p *saveProbe) Append(_ context.Context, d scenario.Definition, _, _ string) (scenario.Version, error) {
	p.writes++
	p.saved = d
	return scenario.Version{Definition: d}, nil
}
func TestScenarioWireLineage(t *testing.T) {
	p := &saveProbe{}
	mux := http.NewServeMux()
	if err := RegisterScenarios(mux, p, false); err != nil {
		t.Fatal(err)
	}
	const draft = `"project_id":"shop","name":"case","steps":[{"id":"s","capability":{"id":"load.http","version":"v1"}}]`
	post := func(path, body string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/v3/scenarios"+path, strings.NewReader("{"+body+"}")))
		if w.Code != want {
			t.Errorf("%s: got %d want %d", body, w.Code, want)
		}
	}
	post("?from_run_id=other", draft, 400)
	post("/s/versions?base_version=v2", `"base_version":"v1",`+draft, 400)
	for _, prefix := range []string{`"from_run_id":""`, `"from_run_id":null`, `"from":null`, `"from":{"id":"s","version":" v1"}`, `"FROM":null`, `"project_id":"other"`, `"PROJECT_ID":"other"`, `"variables":{"a":1,"\u0061":2}`, `"variables":{"raw":"\u0000"}`, `"purpose":"` + string([]byte{255}) + `"`} {
		post("", prefix+","+draft, 400)
	}
	post("/s/versions", `"base_version":"v1","base_version":"v2",`+draft, 400)
	post("/s/versions", `"base_version":" v1",`+draft, 400)
	post("", `"budget_ms":9223372036855,`+draft, 422)
	post("", strings.Replace(draft, `"version":"v1"`, `"version":" v1"`, 1), 422)
	for _, invalid := range []string{`"provider":{"id":"k6 ","version":"v1"}`, `"inputs":{"file":{"artifact":{"id":"f","version":" "}}}`, `"target":" host"`} {
		post("", strings.Replace(draft, `"id":"s"`, `"id":"s",`+invalid, 1), 422)
	}
	post("", `"budget_ms":null,`+draft, 400)
	post("", strings.Replace(draft, `"id":"s"`, `"id":"s","ID":"different"`, 1), 400)
	post("", strings.Replace(draft, `"version":"v1"`, `"version":"v1","Version":"v2"`, 1), 400)
	post("", strings.Replace(draft, `"id":"s"`, `"id":"s","inputs":{"MyKey":{"artifact":{"id":"file","VERSION":"1"}}}`, 1), 400)
	post("", `"model_budget":{},`+draft, 400)
	post("", `"model_budget":{"limit":null},`+draft, 400)
	post("", `"model_budget":{"limit":0,"LIMIT":1},`+draft, 400)
	if p.writes != 0 || len(p.calls) != 0 {
		t.Errorf("invalid input reached storage: %d %+v", p.writes, p.calls)
	}
	post("", `"model_budget":{"limit":0},"budget_ms":9223372036854,"variables":{"model_budget":{},"X":0,"x":false,"big":9007199254740993,"empty":null,"text":"\\u0000"},`+draft, 201)
	if string(p.saved.Variables["big"]) != "9007199254740993" || string(p.saved.Variables["X"]) != "0" || string(p.saved.Variables["x"]) != "false" || string(p.saved.Variables["empty"]) != "null" {
		t.Fatal("changed variable values")
	}
	post("", strings.Replace(draft, `"id":"s"`, `"id":"s","parameters":{"Upper":{"ID":1,"id":2}},"inputs":{"MyKey":{"artifact":{"id":"file","version":"1"}}}`, 1), 201)
	if p.writes != 2 {
		t.Fatal("expected two valid writes")
	}
}
