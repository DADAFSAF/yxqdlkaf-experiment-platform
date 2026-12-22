package bootstrap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type loadDeployment struct {
	location        planner.TargetIdentity
	version, digest string
	targets         map[string]config.LoadTarget
}

func configuredLoad(location config.Registration, settings *config.LoadSettings) (*loadDeployment, error) {
	if settings == nil {
		return nil, nil
	}
	if !validLoadResource(location) || !loadIdentifier(settings.ToolVersion) || !loadDigest(settings.ToolSHA256) || settings.Targets == nil || (len(settings.Targets) == 0 && settings.Execution == nil) {
		return nil, errors.New("load requires an Infra generator, k6 version, lowercase SHA-256 and registered targets")
	}
	d := &loadDeployment{location: targetIdentity(location), version: settings.ToolVersion, digest: settings.ToolSHA256, targets: make(map[string]config.LoadTarget)}
	for _, target := range settings.Targets {
		if !validLoadResource(target.Registration) || !validLoadResource(target.Machine) || !validLoadResource(target.ResetScope) ||
			!validLoadResource(target.ObservationSource) || !loadIdentifier(target.ProjectID) || d.targets[target.ID].ID != "" {
			return nil, errors.New("invalid or duplicate load target registration")
		}
		if !validLoadEndpoint(target.Method, target.URL) || !validLoadAsset(target.Script) || !validLoadAsset(target.Sample) ||
			target.MaxIterationsPerSecond <= 0 || target.MaxVUs <= 0 || target.MaxDurationSeconds <= 0 {
			return nil, errors.New("load target requires a fixed endpoint, script, sample and positive limits")
		}
		d.targets[target.ID] = target
	}
	return d, nil
}

func loadIdentifier(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "\r\n\t\x00")
}

func validLoadResource(r config.Registration) bool {
	return r.Authority == "infra" && loadIdentifier(r.ID) && loadIdentifier(r.Revision)
}

func loadDigest(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil && len(s) == sha256.Size*2 && strings.ToLower(s) == s
}

func validLoadAsset(a config.LoadAsset) bool {
	return loadIdentifier(a.ID) && loadIdentifier(a.Version) && loadDigest(a.SHA256)
}

func validLoadEndpoint(method, endpoint string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
	default:
		return false
	}
	u, err := url.Parse(endpoint)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(endpoint, "?#")
}

func (d *loadDeployment) resolve(step scenario.Step, provider contract.Provider) (planner.StepMaterial, error) {
	if d == nil || provider.Spec.Implementation != capability.K6Implementation || provider.Spec.Executor != capability.NativeExecutor {
		return planner.StepMaterial{}, errors.New("HTTP load requires a registered k6 process binding")
	}
	t, ok := d.targets[step.Target]
	if !ok {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "target", Detail: "unregistered load endpoint"}
	}
	// A new registration revision does not turn a host into a different machine.
	if t.Machine.ID == d.location.ResourceID {
		return planner.StepMaterial{}, &scenario.FieldError{Field: "target", Detail: "load generator and target must be on different Infra machines"}
	}
	intent, err := capability.BuildHTTPLoad(step, contract.Ref{ID: t.Sample.ID, Version: t.Sample.Version}, t.Sample.SHA256, t.Method, t.URL)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	intent.Source = contract.Ref{ID: t.ObservationSource.ID, Version: t.ObservationSource.Revision}
	intent.ToolVersion = d.version
	c := intent.Controls
	switch {
	case c.IterationsPerSecond > t.MaxIterationsPerSecond:
		return planner.StepMaterial{}, &scenario.FieldError{Field: "parameters.iterationsPerSecond", Detail: "rate exceeds target limit"}
	case c.MaxVUs > t.MaxVUs:
		return planner.StepMaterial{}, &scenario.FieldError{Field: "parameters.maxVUs", Detail: "virtual users exceed target limit"}
	case c.DurationSeconds > t.MaxDurationSeconds:
		return planner.StepMaterial{}, &scenario.FieldError{Field: "parameters.durationSeconds", Detail: "duration exceeds target limit"}
	}
	body, err := json.Marshal(intent)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	key, err := processBinding(provider, d.digest, t.Script.SHA256)
	if err != nil {
		return planner.StepMaterial{}, err
	}
	return planner.StepMaterial{
		AdapterContract: contract.Ref{ID: capability.HTTPLoadAdapter, Version: "v1"},
		Target:          targetIdentity(t.Registration),
		Resources: &planner.StepResources{Machine: targetIdentity(t.Machine), ResetScope: targetIdentity(t.ResetScope), ObservationSource: targetIdentity(t.ObservationSource),
			Tool: contract.Ref{ID: key.Provider.ID, Version: d.version}, Script: contract.Ref{ID: t.Script.ID, Version: t.Script.Version}},
		Binding: planner.ExecutionBinding{Provider: provider.Metadata, ProviderImplementation: key.Provider, ExecutorImplementation: key.Executor,
			ContractDigest: key.Digest, ExecutionMode: "process", Location: d.location, ToolArtifactSHA256: d.digest, SupportArtifactSHA256: t.Script.SHA256},
		Limits:   map[string]int64{"max_iterations_per_second": t.MaxIterationsPerSecond, "max_vus": t.MaxVUs, "max_duration_seconds": t.MaxDurationSeconds},
		BudgetMS: c.DurationSeconds*time.Second.Milliseconds() + processEndBudgetMS,
		Outputs:  map[string]planner.Output{"load_observation": {Availability: planner.DuringOperation}, "summary": {Availability: planner.AfterExit, RequiredForSuccess: true}},
		Intent:   body,
	}, nil
}
