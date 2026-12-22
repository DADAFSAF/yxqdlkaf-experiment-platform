package bootstrap

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

var harnessIdentifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

type harnessDeployment struct {
	service config.Registration
	baseURL string
	targets map[string]config.HarnessTarget
}

func configuredHarness(settings *config.HarnessSettings) (*harnessDeployment, error) {
	if settings == nil {
		return nil, nil
	}
	u, err := url.Parse(settings.BaseURL)
	if err != nil || !validRegistration(settings.Registration) || u.Hostname() == "" || u.User != nil || u.RawQuery != "" ||
		u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) ||
		!filepath.IsAbs(settings.TokenFile) || len(settings.Targets) == 0 {
		return nil, errors.New("Harness deployment requires a registered service, token file and project profiles")
	}
	d := &harnessDeployment{service: settings.Registration, baseURL: strings.TrimRight(u.String(), "/"),
		targets: make(map[string]config.HarnessTarget, len(settings.Targets))}
	for _, target := range settings.Targets {
		if !validRegistration(target.Registration) || strings.TrimSpace(target.ProjectID) == "" ||
			!harnessIdentifier.MatchString(target.ProfileRef) || d.targets[target.ID].ID != "" {
			return nil, errors.New("invalid or duplicate registered Harness profile")
		}
		if target.Readiness != "" && target.Readiness != contract.HarnessRunningV1 && target.Readiness != contract.HarnessLiveV1 {
			return nil, errors.New("unsupported Harness readiness condition")
		}
		if target.RecordAssertion != nil && !target.RecordAssertion.Valid() {
			return nil, errors.New("invalid Harness record assertion")
		}
		if target.ExecutionMode == "" {
			target.ExecutionMode = "check"
		}
		if !capability.ValidHarnessBudget(target.ExecutionMode, target.Budget) {
			return nil, errors.New("invalid Harness execution mode or budget")
		}
		if len(target.InputFields) > 16 || len(target.InputKeys) > 16 || len(target.InputKeys) > 0 && len(target.InputFields) > 0 {
			return nil, errors.New("register up to 16 Harness inputs using either input_fields or input_keys")
		}
		for name, kind := range target.InputFields {
			if !harnessIdentifier.MatchString(name) || (kind != "string" && kind != "integer" && kind != "boolean" && kind != "date") {
				return nil, errors.New("invalid Harness input field")
			}
		}
		if len(target.InputKeys) > 0 {
			target.InputFields = make(map[string]string, len(target.InputKeys))
			for _, name := range target.InputKeys {
				if _, exists := target.InputFields[name]; exists || !harnessIdentifier.MatchString(name) {
					return nil, errors.New("invalid or duplicate Harness input key")
				}
				target.InputFields[name] = "primitive"
			}
		}
		if profile := target.Comparison; profile != nil {
			if !harnessIdentifier.MatchString(profile.Model) || !harnessIdentifier.MatchString(profile.Tools) ||
				!harnessIdentifier.MatchString(profile.Environment) || target.InputFields[profile.ContextField] != "string" {
				return nil, errors.New("Harness comparison requires model, tools and environment versions and a registered string context field")
			}
		}
		d.targets[target.ID] = target
	}
	return d, nil
}

// HarnessControlBinding identifies the configured service independently of its rotating token.
func HarnessControlBinding(directory *catalog.Catalog, settings *config.HarnessSettings) (dispatch.Binding, error) {
	d, err := configuredHarness(settings)
	if err != nil || d == nil {
		return dispatch.Binding{}, err
	}
	ref := contract.Ref{ID: capability.HarnessProvider, Version: "v1"}
	provider, ok := directory.Provider(ref)
	if !ok {
		return dispatch.Binding{}, errors.New("registered Harness declaration unavailable")
	}
	return d.binding(provider)
}

func (d *harnessDeployment) binding(provider contract.Provider) (dispatch.Binding, error) {
	if provider.Spec.Implementation != capability.HarnessProvider || provider.Spec.Executor != capability.HarnessExecutor {
		return dispatch.Binding{}, errors.New("Harness task requires its registered remote binding")
	}
	body, err := json.Marshal(struct {
		Service config.Registration
		BaseURL string
	}{d.service, d.baseURL})
	if err != nil {
		return dispatch.Binding{}, err
	}
	serviceSHA := sha256.Sum256(body)
	p, e := contract.Ref{ID: capability.HarnessProvider, Version: "v1"}, contract.Ref{ID: capability.HarnessExecutor, Version: "v1"}
	digest, err := bindingDigest(p, e, provider, hex.EncodeToString(serviceSHA[:]), "")
	return dispatch.Binding{Provider: p, Executor: e, Digest: digest}, err
}

func (d *harnessDeployment) resolve(step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	if d == nil {
		return planner.StepMaterial{}, errors.New("Harness execution is not configured")
	}
	target, ok := d.targets[step.Target]
	if !ok || len(step.Inputs) != 0 {
		return planner.StepMaterial{}, errors.New("Harness task requires a registered profile")
	}
	binding, err := d.binding(provider)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	var timeout int64
	if json.Unmarshal(step.Parameters["timeoutSeconds"], &timeout) != nil || timeout < 1 || timeout > 300 {
		return planner.StepMaterial{}, errors.New("invalid Harness step timeout")
	}
	draft := capability.HarnessTaskIntent{ProfileRef: target.ProfileRef, Mode: target.ExecutionMode, Budget: target.Budget}
	if data := step.Parameters["input"]; len(data) != 0 {
		if json.Unmarshal(data, &draft.Input) != nil || draft.Input == nil || len(data) > 12*1024 {
			return planner.StepMaterial{}, errors.New("invalid Harness input object")
		}
		for key, field := range draft.Input {
			if !harnessInputValue(field, target.InputFields[key]) {
				return planner.StepMaterial{}, errors.New("Harness input does not match the registered field or type")
			}
		}
	}
	if len(draft.Input) != len(target.InputFields) {
		return planner.StepMaterial{}, errors.New("Harness input must contain all registered fields")
	}
	body, err := json.Marshal(draft)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	service := targetIdentity(d.service)
	limits := make(map[string]int64, len(target.Budget))
	for name, value := range target.Budget {
		limits[name] = int64(value)
	}
	return planner.StepMaterial{
		Limits:          limits,
		AdapterContract: contract.Ref{ID: capability.HarnessAdapter, Version: "v1"},
		Target:          targetIdentity(target.Registration), BudgetMS: timeout * 1000, Intent: body,
		Binding: planner.ExecutionBinding{Readiness: target.Readiness, Comparison: target.Comparison, RecordAssertion: target.RecordAssertion, Provider: provider.Metadata, ProviderImplementation: binding.Provider,
			ExecutorImplementation: binding.Executor, ContractDigest: binding.Digest, ExecutionMode: "http",
			Location: service, RemoteIdentity: &service, HandleScope: "harness-task"},
	}, nil
}

func harnessInputValue(raw json.RawMessage, kind string) bool {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return false
	}
	var text string
	var number int64
	var flag bool
	if json.Unmarshal(raw, &text) == nil {
		if kind == "date" {
			date, err := time.Parse(time.DateOnly, text)
			return err == nil && date.Year() > 0 && date.Format(time.DateOnly) == text
		}
		return (kind == "string" || kind == "primitive") && utf8.RuneCountInString(text) <= 1024 && strings.IndexFunc(text, func(r rune) bool { return r < 32 }) < 0
	}
	return (kind == "integer" || kind == "primitive") && json.Unmarshal(raw, &number) == nil ||
		(kind == "boolean" || kind == "primitive") && json.Unmarshal(raw, &flag) == nil
}

func sameExecutionBinding(first, second planner.ExecutionBinding) bool {
	return reflect.DeepEqual(first, second)
}

func sameHarnessIntent(previous, expected json.RawMessage) bool {
	var a, b capability.HarnessTaskIntent
	if json.Unmarshal(previous, &a) != nil || json.Unmarshal(expected, &b) != nil {
		return false
	}
	left, errA := json.Marshal(a)
	right, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(left, right)
}
