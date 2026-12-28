package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

var taskField = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_-]{0,63}$")
var taskRoute = regexp.MustCompile("^(/[a-zA-Z0-9_-]+)+$")

// Handles occupy one complete segment. Two templates can address the
// same POST endpoint even when their placeholder positions differ.
func taskPathsOverlap(left, right string) bool {
	a, b := strings.Split(left, "/"), strings.Split(right, "/")
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && a[i] != "{handle}" && b[i] != "{handle}" {
			return false
		}
	}
	return true
}

func validTaskModel(t config.HTTPTask) bool {
	m := t.Model
	if m == nil {
		return true
	}
	if m.ScoreInput {
		if _, collision := t.Arguments["score_evidence"]; collision || t.TimeoutKey == "score_evidence" || t.RequestKey == "score_evidence" {
			return false
		}
	}
	c := m.Comparison
	if m.Calls < 1 || m.Calls > 1_000_000 || !m.Assertion.Valid() ||
		strings.TrimSpace(c.Model) == "" || strings.TrimSpace(c.Environment) == "" || strings.TrimSpace(c.Tools) == "" ||
		m.InputFields[c.ContextField] != "string" {
		return false
	}
	for _, name := range []string{"input", "model_calls"} {
		if _, found := t.Arguments[name]; found || name == t.TimeoutKey || name == t.RequestKey {
			return false
		}
	}
	for name, kind := range m.InputFields {
		if !taskField.MatchString(name) {
			return false
		}
		switch kind {
		case "string", "integer", "date", "boolean":
		default:
			return false
		}
	}
	// Model observations can never identify a task or prove its release.
	// RequestKey is echoed in the response only on routes with lookup.
	for _, field := range []string{"usage_complete", "trace", "trace_id", "result", "execution_ms", "queue_wait_ms", "mcp_calls", "real_model_calls", "total_tokens", "cost_usd_micros"} {
		if field == t.Released || field == t.Status || field == t.Handle || t.Lookup != "" && field == t.RequestKey {
			return false
		}
	}
	for _, key := range t.Evidence {
		if key == "result" || key == "trace" || key == "trace_id" {
			return false
		}
	}
	return true
}

func taskInput(m *config.TaskModel, raw json.RawMessage) (map[string]any, error) {
	var values map[string]json.RawMessage
	invalid := &scenario.FieldError{Field: "parameters.input", Detail: "expected the exact input fields and types registered for the model task"}
	if json.Unmarshal(raw, &values) != nil || len(values) != len(m.InputFields) {
		return nil, invalid
	}
	input := make(map[string]any, len(values))
	for key, kind := range m.InputFields {
		v := values[key]
		if len(v) == 0 || string(v) == "null" {
			return nil, invalid
		}
		switch kind {
		case "string", "date":
			var s string
			if json.Unmarshal(v, &s) != nil || strings.TrimSpace(s) == "" {
				return nil, invalid
			}
			if kind == "date" {
				if _, err := time.Parse(time.DateOnly, s); err != nil {
					return nil, invalid
				}
			}
			input[key] = s
		case "integer":
			var n int64
			if json.Unmarshal(v, &n) != nil || n < -9007199254740991 || n > 9007199254740991 {
				return nil, invalid
			}
			input[key] = n
		case "boolean":
			var b bool
			if json.Unmarshal(v, &b) != nil {
				return nil, invalid
			}
			input[key] = b
		}
	}
	return input, nil
}

func validTask(t config.HTTPTask) bool {
	if !validTaskModel(t) {
		return false
	}
	u := contract.ParseHTTPEndpoint(t.Origin)
	if u == nil || t.Origin != u.Scheme+"://"+u.Host || !validRegistration(t.Registration) || strings.TrimSpace(t.ProjectID) == "" {
		return false
	}
	if t.Readiness != "" && t.Readiness != contract.TaskRunningV1 && t.Readiness != contract.TaskLiveV1 {
		return false
	}
	if t.InstanceID != "" && !taskField.MatchString(t.InstanceID) {
		return false
	}
	if t.CredentialEnv != "" && (!strings.HasPrefix(t.CredentialEnv, "PG_TASK_TOKEN_") || !taskField.MatchString(t.CredentialEnv) || u.Scheme != "https" && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1") {
		return false
	}
	if t.InspectMethod != "" && t.InspectMethod != "GET" && t.InspectMethod != "POST" {
		return false
	}
	if t.StopMethod == "POST" && (taskPathsOverlap(t.Start, t.Stop) ||
		t.InspectMethod == "POST" && taskPathsOverlap(t.Inspect, t.Stop)) {
		return false
	}
	if !taskRoute.MatchString(t.Start) || (t.Stop == "") != (t.StopMethod == "") ||
		t.StopMethod != "" && t.StopMethod != "POST" && t.StopMethod != "DELETE" {
		return false
	}
	for i, path := range []string{t.Inspect, t.Stop} {
		if i == 1 && path == "" {
			continue
		}
		if i == 0 && t.InspectMethod == "POST" && taskRoute.MatchString(path) {
			continue
		}
		if strings.Count(path, "{handle}") != 1 || !strings.Contains(path+"/", "/{handle}/") || !taskRoute.MatchString(strings.Replace(path, "{handle}", "task", 1)) {
			return false
		}
	}
	if t.Lookup != "" && (t.RequestKey == t.Handle || t.RequestKey == t.Status || t.RequestKey == t.Released || strings.Count(t.Lookup, "{operation}") != 1 || !strings.Contains(t.Lookup+"/", "/{operation}/") || !taskRoute.MatchString(strings.Replace(t.Lookup, "{operation}", "key", 1))) {
		return false
	}
	if t.RequestKey == t.TimeoutKey || t.Status == t.Handle || t.Status == t.Released || t.Handle == t.Released {
		return false
	}
	for _, key := range []string{t.RequestKey, t.TimeoutKey, t.Handle, t.Status, t.Released} {
		if !taskField.MatchString(key) {
			return false
		}
	}
	for k := range t.Arguments {
		if !taskField.MatchString(k) || k == t.TimeoutKey || k == t.RequestKey {
			return false
		}
	}
	for k, v := range t.Evidence {
		if !taskField.MatchString(k) || !taskField.MatchString(v) {
			return false
		}
	}
	seen := map[string]bool{}
	for raw, state := range t.States {
		if raw == "" {
			return false
		}
		switch state {
		case "running", "succeeded", "failed", "cancelled":
			seen[state] = true
		default:
			return false
		}
	}
	return seen["running"] && seen["succeeded"] && seen["failed"]
}

// TaskBinding includes the entire route and response map. Changed declarations
// cannot take over an old operation even if they retain the same target ID.
func TaskBinding(t config.HTTPTask, p contract.Provider) (planner.ExecutionBinding, error) {
	if !validTask(t) || p.Spec.Implementation != capability.HTTPTaskAdapter || p.Spec.Executor != capability.HTTPTaskExecutor {
		return planner.ExecutionBinding{}, errors.New("invalid HTTP task mapping")
	}
	route, err := routeDigest(t)
	if err != nil {
		return planner.ExecutionBinding{}, err
	}
	scope := "http-task"
	if t.Lookup != "" {
		scope = "http-task-lookup"
	}
	identity := targetIdentity(t.Registration)
	key, err := processBinding(p, route, "")
	var rule *contract.RecordAssertion
	var comparison *contract.ComparisonProfile
	if t.Model != nil {
		rule, comparison = &t.Model.Assertion, &t.Model.Comparison
	}
	return planner.ExecutionBinding{RecordAssertion: rule, Comparison: comparison, Readiness: t.Readiness, Provider: p.Metadata, ProviderImplementation: key.Provider, ExecutorImplementation: key.Executor, ContractDigest: key.Digest, Location: identity, RemoteIdentity: &identity, ExecutionMode: "http", HandleScope: scope, InspectOnly: t.Stop == ""}, err
}
func taskMaterial(d recordingDeployment, _ context.Context, s scenario.Step, p contract.Provider) (planner.StepMaterial, error) {
	t, ok := d.tasks[s.Target]
	if !ok || len(s.Inputs) != 0 {
		return planner.StepMaterial{}, errors.New("unregistered HTTP task target or invalid inputs")
	}
	binding, err := TaskBinding(t, p)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	raw, scoring := s.Parameters["scoreFrom"]
	if scoring != (t.Model != nil && t.Model.ScoreInput) {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "parameters.scoreFrom", Detail: "score source must match a registered scoring target"}
	}
	if scoring {
		var source planner.ScoreSource
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || len(fields) < 2 || len(fields) > 3 || fields["step"] == nil || fields["output"] == nil || len(fields) == 3 && string(fields["optional"]) != "true" && string(fields["optional"]) != "false" || json.Unmarshal(raw, &source) != nil || source.Step == "" || source.Output != "records" {
			return planner.StepMaterial{}, &scenario.FieldError{Field: "parameters.scoreFrom", Detail: "select a step and its records output"}
		}
		binding.ScoreFrom = &source
	}
	var seconds int64
	if json.Unmarshal(s.Parameters["timeoutSeconds"], &seconds) != nil || seconds < 1 || seconds > 3600 {
		return planner.StepMaterial{}, errors.New("invalid HTTP task duration")
	}
	body := map[string]any{t.TimeoutKey: seconds}
	for k, v := range t.Arguments {
		body[k] = v
	}
	var limits map[string]int64
	if t.Model != nil {
		input, err := taskInput(t.Model, s.Parameters["input"])
		if err != nil {
			return planner.StepMaterial{}, err
		}
		body["input"], body["model_calls"] = input, t.Model.Calls
		limits = map[string]int64{"model_calls": t.Model.Calls}
	} else if len(s.Parameters["input"]) != 0 {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "parameters.input", Detail: "ordinary HTTP task does not accept model inputs"}
	}
	payload, err := json.Marshal(capability.HTTPTaskIntent{Path: t.Start, Key: t.RequestKey, Body: body})
	return planner.StepMaterial{AdapterContract: contract.Ref{ID: capability.HTTPTaskAdapter, Version: "v1"}, Binding: binding, Limits: limits, Target: targetIdentity(t.Registration), BudgetMS: seconds * 1000, Intent: payload}, err
}
func taskTarget(d recordingDeployment, _ context.Context, e planner.Execution, s planner.ExecutionStep) error {
	if t, ok := d.tasks[s.Target.ResourceID]; !ok || t.ProjectID != e.ProjectID {
		return targetError(s, "task target unavailable for project")
	}
	return nil
}
func taskMatches(s planner.ExecutionStep, m planner.StepMaterial) bool {
	var a, b capability.HTTPTaskIntent
	return json.Unmarshal(s.Intent, &a) == nil && json.Unmarshal(m.Intent, &b) == nil && reflect.DeepEqual(a, b) && len(s.Inputs) == 0 && maps.Equal(s.Limits, m.Limits)
}

// ScenarioReferenceMappers installs the import mapping for each known step contract.
func ScenarioReferenceMappers() map[scenario.Ref]scenario.StepReferenceMapper {
	return map[scenario.Ref]scenario.StepReferenceMapper{capability.HTTPTaskRef: mapHTTPScoreReference}
}

func mapHTTPScoreReference(parameters map[string]json.RawMessage, resolve func(string, scenario.Gate) string) error {
	if parameters["scoreFrom"] == nil {
		return nil
	}
	var fields map[string]json.RawMessage
	var node, output string
	if json.Unmarshal(parameters["scoreFrom"], &fields) != nil ||
		json.Unmarshal(fields["output"], &output) != nil || output != "records" ||
		json.Unmarshal(fields["step"], &node) != nil || node == "" {
		return &scenario.FieldError{Field: "parameters.scoreFrom", Detail: "select a step and its records output"}
	}
	mapped := resolve(node, scenario.AfterSuccess)
	if mapped == "" {
		return &scenario.FieldError{Field: "parameters.scoreFrom.step", Detail: "scoring source requires an explicit after_success dependency"}
	}
	fields["step"], _ = json.Marshal(mapped)
	raw, err := json.Marshal(fields)
	if err == nil {
		parameters["scoreFrom"] = raw
	}
	return err
}
