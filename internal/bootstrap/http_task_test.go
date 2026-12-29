package bootstrap

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestHTTPTaskBinding(t *testing.T) {
	dir, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := dir.Provider(contract.Ref{ID: "http-task", Version: "v1"})
	if !ok {
		t.Fatal("missing provider")
	}
	spec := config.HTTPTask{Registration: config.Registration{ID: "target", Authority: "test", Revision: "1"}, ProjectID: "shop", Origin: "https://tasks.invalid",
		Start: "/jobs", Inspect: "/jobs", InspectMethod: "POST", Stop: "/jobs/{handle}", StopMethod: "DELETE",
		RequestKey: "key", TimeoutKey: "ttl", Handle: "job", Status: "state", Released: "released",
		States: map[string]string{"OK": "succeeded", "WAIT": "running", "ERR": "failed"}}
	t.Run("scoring-evidence", func(t *testing.T) {
		target := spec
		target.Model = &config.TaskModel{ScoreInput: true, Calls: 1, InputFields: map[string]string{"ctx": "string"},
			Comparison: contract.ComparisonProfile{ContextField: "ctx", Environment: "e", Tools: "t", Model: "m"},
			Assertion:  contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "grade/1", Field: "grade", Required: []string{"pass"}}}
		d := recordingDeployment{tasks: map[string]config.HTTPTask{"target": target}}
		step := scenario.Step{Target: "target", Parameters: map[string]json.RawMessage{"input": []byte(`{"ctx":"judge"}`), "timeoutSeconds": []byte("10")}}
		for _, bad := range []string{"", `{"step":"a","output":"raw"}`, `{"step":"a","output":"records","optional":null}`} {
			if bad != "" {
				step.Parameters["scoreFrom"] = []byte(bad)
			}
			if _, err := taskMaterial(d, t.Context(), step, p); err == nil {
				t.Fatal("invalid source accepted")
			}
		}
		step.Parameters["scoreFrom"] = []byte(`{"step":"a","output":"records"}`)
		m, err := taskMaterial(d, t.Context(), step, p)
		if err != nil || m.Binding.ScoreFrom == nil || m.Binding.ScoreFrom.Step != "a" {
			t.Fatalf("lost binding: %+v %v", m.Binding, err)
		}
		remap := ScenarioReferenceMappers()[capability.HTTPTaskRef]
		if err := remap(step.Parameters, func(string, scenario.Gate) string { return "" }); err == nil {
			t.Fatal("import accepted an omitted scoring source without a connection")
		}
		if err := remap(step.Parameters, func(node string, gate scenario.Gate) string {
			if node == "a" && gate == scenario.AfterSuccess {
				return "imported-a"
			}
			return ""
		}); err != nil {
			t.Fatal(err)
		}
		m, err = taskMaterial(d, t.Context(), step, p)
		if err != nil || m.Binding.ScoreFrom == nil || m.Binding.ScoreFrom.Step != "imported-a" {
			t.Fatalf("import lost scoring reference: %+v %v", m.Binding, err)
		}
		target.Model.ScoreInput = false
		if _, err := taskMaterial(d, t.Context(), step, p); err == nil {
			t.Fatal("unregistered recipient")
		}
	})
	t.Run("cost-policy", func(t *testing.T) {
		target := spec
		target.Model = &config.TaskModel{
			Calls: 2, InputFields: map[string]string{"ctx": "string"},
			Comparison: contract.ComparisonProfile{ContextField: "ctx", Model: "m", Tools: "t", Environment: "e"},
			Assertion:  contract.RecordAssertion{Version: contract.RequiredRecordsV1, Schema: "v1", Field: "items", Required: []string{"ok"}},
		}
		legacy, err := json.Marshal(config.PreviewSettings{HTTPTasks: []config.HTTPTask{target}})
		if err != nil || bytes.Contains(legacy, []byte("simulated_cost")) {
			t.Fatalf("default changed legacy declaration: %v", err)
		}
		path := filepath.Join(t.TempDir(), "binding.json")
		load := func(raw []byte) planner.StepMaterial {
			t.Helper()
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			settings, err := config.ReadPreviewSettings(path)
			if err != nil {
				t.Fatal(err)
			}
			d := recordingDeployment{tasks: map[string]config.HTTPTask{"target": settings.HTTPTasks[0]}}
			step := scenario.Step{Target: "target", Parameters: map[string]json.RawMessage{
				"input": []byte(`{"ctx":"A"}`), "timeoutSeconds": []byte("10"),
			}}
			material, err := taskMaterial(d, t.Context(), step, p)
			if err != nil {
				t.Fatal(err)
			}
			return material
		}
		withCostPolicy := func(value string) []byte {
			return bytes.Replace(legacy, []byte(`"model":{`), []byte(`"model":{"simulated_cost":`+value+`,`), 1)
		}
		original, disabled := load(legacy), load(withCostPolicy("false"))
		simulated, reloaded := load(withCostPolicy("true")), load(withCostPolicy("true"))
		if original.Binding.ContractDigest != disabled.Binding.ContractDigest ||
			simulated.Binding.ContractDigest == original.Binding.ContractDigest ||
			simulated.Binding.ContractDigest != reloaded.Binding.ContractDigest {
			t.Fatal("cost policy was not frozen consistently across reloads")
		}
		if !bytes.Equal(original.Intent, simulated.Intent) || simulated.Limits["model_calls"] != 2 {
			t.Fatal("local cost policy changed task payload or budget")
		}
	})
	t.Run("model-control-fields", func(t *testing.T) {
		model := spec
		model.Model = &config.TaskModel{
			Calls: 1, InputFields: map[string]string{"context": "string"},
			Comparison: contract.ComparisonProfile{Model: "m", Tools: "tools", Environment: "test", ContextField: "context"},
			Assertion:  contract.RecordAssertion{Version: contract.ExactSequenceV1, Schema: "test/1", Field: "steps", Required: []string{"one"}},
		}
		if _, err := TaskBinding(model, p); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"usage_complete", "trace", "trace_id", "result", "execution_ms", "queue_wait_ms", "mcp_calls", "real_model_calls", "total_tokens", "cost_usd_micros"} {
			for _, role := range []string{"release", "handle", "status", "owner"} {
				task := model
				switch role {
				case "release":
					task.Released = field
				case "handle":
					task.Handle = field
				case "status":
					task.Status = field
				case "owner":
					task.Lookup, task.RequestKey = "/lookup/{operation}", field
				}
				if _, err := TaskBinding(task, p); err == nil {
					t.Errorf("accepted model field %s as %s", field, role)
				}
			}
		}
		for _, field := range []string{"trace", "trace_id"} {
			model.Evidence = map[string]string{"detail": field}
			if _, err := TaskBinding(model, p); err == nil {
				t.Errorf("model task must not archive raw %s as evidence", field)
			}
		}
	})
	binding, err := TaskBinding(spec, p)
	if err != nil {
		t.Fatal(err)
	}
	if binding.Readiness != "" {
		t.Fatal("unexpected default readiness")
	}
	ready := spec
	ready.Readiness = contract.TaskRunningV1
	bound, err := TaskBinding(ready, p)
	if err != nil || bound.Readiness != ready.Readiness || bound.ContractDigest == binding.ContractDigest {
		t.Fatalf("readiness not frozen: %+v %v", bound, err)
	}
	ready.Readiness = contract.CaptureOpenV1
	if _, err := TaskBinding(ready, p); err == nil {
		t.Fatal("accepted incompatible readiness")
	}
	reordered := p
	reordered.Spec.Operations = []contract.Action{contract.ActionStop, contract.ActionStart, contract.ActionInspect}
	after, err := TaskBinding(spec, reordered)
	if err != nil || after.ContractDigest != binding.ContractDigest || reordered.Spec.Operations[0] != contract.ActionStop {
		t.Errorf("same operations must preserve binding without mutating the declaration: %v", err)
	}
	for name, change := range map[string]func(*config.HTTPTask, *contract.Provider){
		"stop path":    func(t *config.HTTPTask, _ *contract.Provider) { t.Stop = "/jobs/{handle}/stop" },
		"stop verb":    func(t *config.HTTPTask, _ *contract.Provider) { t.StopMethod = "POST" },
		"tool version": func(_ *config.HTTPTask, p *contract.Provider) { p.Metadata.Version = "v2" },
		"operation set": func(_ *config.HTTPTask, p *contract.Provider) {
			p.Spec.Operations = []contract.Action{contract.ActionInspect, contract.ActionStart}
		},
	} {
		route, decl := spec, p
		change(&route, &decl)
		got, err := TaskBinding(route, decl)
		if err != nil || got.ContractDigest == binding.ContractDigest {
			t.Errorf("missing binding distinction for %s: %v", name, err)
		}
	}
	// A read-only POST must not resolve to a stop route, even when
	// the service chooses a handle matching a literal path segment.
	for _, tc := range []struct {
		inspect, stop string
		valid         bool
	}{
		{"/jobs/state", "/jobs/{handle}", false},
		{"/jobs/{handle}/state", "/jobs/cancel/{handle}", false},
		{"/jobs/{handle}/state", "/jobs/{handle}/cancel", true},
		{"/jobs/{handle}", "/jobs/{handle}/cancel", true},
		{"/status", "/jobs/{handle}", true},
	} {
		route := spec
		route.Inspect, route.Stop, route.StopMethod = tc.inspect, tc.stop, "POST"
		if _, err := TaskBinding(route, p); (err == nil) != tc.valid {
			t.Errorf("inspect %s, stop %s: expected valid=%v, got %v", tc.inspect, tc.stop, tc.valid, err)
		}
	}
	d := recordingDeployment{tasks: map[string]config.HTTPTask{spec.ID: spec}}
	step := planner.ExecutionStep{Target: targetIdentity(spec.Registration)}
	if taskTarget(d, t.Context(), planner.Execution{ProjectID: "other"}, step) == nil {
		t.Fatal("accepted foreign task")
	}
	changed := spec
	changed.Status = "phase"
	next, err := TaskBinding(changed, p)
	if err != nil || binding.ContractDigest == next.ContractDigest {
		t.Fatal("response mapping drift")
	}
	observe := spec
	observe.Stop, observe.StopMethod = "", ""
	readonly, err := TaskBinding(observe, p)
	if err != nil || !readonly.InspectOnly || readonly.ContractDigest == binding.ContractDigest || binding.InspectOnly {
		t.Fatal("stop capability not frozen")
	}
	for _, origin := range []string{"https://tasks.invalid:443", "http://[::1]:65535"} {
		candidate := spec
		candidate.Origin = origin
		if _, err := TaskBinding(candidate, p); err != nil {
			t.Fatalf("valid task origin %q: %v", origin, err)
		}
	}
	for _, mutate := range []func(*config.HTTPTask){
		func(s *config.HTTPTask) { s.Origin = "https://tasks.invalid:" },
		func(s *config.HTTPTask) { s.Origin = "https://tasks.invalid:0" },
		func(s *config.HTTPTask) { s.Origin = "http://[::1]:65536" },
		func(s *config.HTTPTask) { s.Stop = "" },
		func(s *config.HTTPTask) { s.StopMethod = "" },
		func(s *config.HTTPTask) { s.Stop = s.Inspect },
		func(s *config.HTTPTask) { s.Start = "/jobs/submit"; s.StopMethod = "POST" },
		func(s *config.HTTPTask) { s.Origin = "http://example.org"; s.CredentialEnv = "PG_TASK_TOKEN_TEST" },
		func(s *config.HTTPTask) { s.Stop = "/jobs/{handle}/../all" },
		func(s *config.HTTPTask) { s.Arguments = map[string]string{"key": "fixed"} },
		func(s *config.HTTPTask) { s.Released = s.Status },
	} {
		invalid := spec
		mutate(&invalid)
		if validTask(invalid) {
			t.Fatalf("accepted invalid mapping %+v", invalid)
		}
	}
}
