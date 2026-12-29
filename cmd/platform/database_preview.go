package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func installPreview(handler *http.ServeMux, db *sql.DB, settings config.DatabaseSettings) error {
	directory, err := bootstrap.LoadCatalog()
	if err != nil {
		return err
	}
	return startupRecovery{directory: directory}.installPreview(handler, db, settings, nil, true)
}

func (r startupRecovery) installPreview(handler *http.ServeMux, db *sql.DB, settings config.DatabaseSettings, open transport.OpenEvidenceBody, hasRuntime bool) error {
	directory, deployment := r.directory, r.preview
	var err error
	var preview transport.Previewer
	if !settings.Isolated() {
		if deployment == nil {
			deployment, err = config.ReadPreviewSettings(settings.PreviewBindingsPath)
		}
		if err != nil {
			return err
		}
		if deployment != nil {
			freezer := planner.Freezer{
				Store:             persistence.Plans{DB: db},
				CurrentGeneration: func(context.Context) (string, error) { return settings.Generation, nil },
			}
			files := previewFiles{persistence.ArtifactIndex{DB: db}, open}
			service, err := bootstrap.RecordingPreview(directory, persistence.Scenarios{DB: db}, freezer, *deployment, files)
			if err != nil {
				return err
			}
			p := retryPreview{noRuntime: !hasRuntime, trafficEnabled: settings.RecordingExecutionPath != "", directory: directory, deployment: deployment, freezer: freezer,
				runs: persistence.Runs{DB: db}, check: func(ctx context.Context, p planner.Snapshot) error {
					return bootstrap.ValidateTrafficPlan(ctx, directory, *deployment, files, p)
				}}
			bootstrap.RequireIndependentReset(&service, p.UnavailableReason(capability.HTTPLoadRef) == "")
			service.CanExecute = p.canExecute
			p.Previewer = service
			preview = p
		}
	}
	return transport.RegisterPreview(handler, directory, preview, bootstrap.DefaultRecordingBudgetMS, settings.Isolated())
}

type retryPreview struct {
	noRuntime      bool
	trafficEnabled bool
	directory      *catalog.Catalog
	transport.Previewer
	deployment *config.PreviewSettings
	freezer    planner.Freezer
	runs       persistence.Runs
	check      func(context.Context, planner.Snapshot) error
}

func requireExecutable(e planner.Execution) error {
	if e.Eligibility != planner.Executable {
		return errors.Join(runtime.ErrUnsupportedPlan, &planner.RelationshipError{Field: "eligibility", Detail: "execution eligibility not frozen; preview again"})
	}
	return nil
}

func (p retryPreview) canExecute(e planner.Execution) bool {
	for _, step := range e.Steps {
		if p.UnavailableReason(step.Capability) != "" {
			return false
		}
	}
	return bootstrap.AllowsExecution(p.directory, *p.deployment, e)
}

func (p retryPreview) trafficReason() string {
	if len(p.deployment.Targets) == 0 {
		return "traffic_not_registered"
	}
	if !p.trafficEnabled {
		return "traffic_preview_only"
	}
	return ""
}

// UnavailableReason checks the deployment binding before runtime availability.
func (p retryPreview) UnavailableReason(ref contract.Ref) string {
	if reason := p.bindingReason(ref); reason != "" {
		return reason
	}
	if p.noRuntime {
		return "runtime_preview_only"
	}
	return ""
}

// ModelTargets lists the configured model inputs for HTTP task previews.
func (p retryPreview) ModelTargets(ref contract.Ref) []transport.ModelTarget {
	if ref != capability.HTTPTaskRef || p.deployment == nil {
		return nil
	}
	var targets []transport.ModelTarget
	for _, t := range p.deployment.HTTPTasks {
		if m := t.Model; m != nil {
			targets = append(targets, transport.ModelTarget{ScoreInput: m.ScoreInput, Project: t.ProjectID, Target: t.ID, Calls: m.Calls, Context: m.Comparison.ContextField, Fields: m.InputFields})
		}
	}
	return targets
}

func (p retryPreview) bindingReason(ref contract.Ref) string {
	d := p.deployment
	if p.directory != nil {
		if entry, ok := p.directory.Capability(ref); ok && (entry.Spec.Adapter == capability.HTTPRecordAdapter || entry.Spec.Adapter == capability.HTTPReplayAdapter) {
			return p.trafficReason()
		}
	}
	return p.registeredReason(ref, d)
}

func (p retryPreview) registeredReason(ref contract.Ref, d *config.PreviewSettings) string {
	switch ref {
	case capability.HTTPTaskRef:
		if d == nil || len(d.HTTPTasks) == 0 {
			return "http_task_not_registered"
		}
	case capability.HTTPLoadRef:
		return loadReason(d)
	case capability.NetworkLatencyRef:
		return latencyReason(d)
	case contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}, contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}:
		return p.trafficReason()
	case capability.ComparisonRef, capability.GeneratorRef:
		return comparisonReason(ref, d)
	}
	return ""
}

func loadReason(d *config.PreviewSettings) string {
	if d == nil || d.Load == nil || len(d.Load.Targets) == 0 {
		return "load_not_registered"
	}
	if d.Load.Execution == nil {
		return "load_preview_only"
	}
	if d.Load.Execution.Unavailable {
		return "load_tool_unavailable"
	}
	for _, target := range d.Load.Targets {
		if !d.Load.Execution.DisabledScripts[target.Script.SHA256] {
			return ""
		}
	}
	return "load_script_unavailable"
}

func latencyReason(d *config.PreviewSettings) string {
	if d == nil || len(d.LatencyTargets) == 0 {
		return "latency_not_registered"
	}
	for _, route := range d.LatencyTargets {
		if route.Control == nil || d.Load == nil || d.Load.Execution == nil || d.Load.Execution.Unavailable {
			continue
		}
		for _, target := range d.Load.Targets {
			if route.LoadTarget == target.Registration && !d.Load.Execution.DisabledScripts[target.Script.SHA256] {
				return ""
			}
		}
	}
	return "latency_preview_only"
}

func comparisonReason(ref contract.Ref, d *config.PreviewSettings) string {
	if d == nil || d.Comparison == nil || len(d.Comparison.Targets) == 0 {
		return "comparison_not_registered"
	}
	return comparisonUnavailableReason(ref, d.Comparison)
}

// comparisonUnavailableReason keeps preview-only bindings visible until runtime checks are configured.
func comparisonUnavailableReason(ref contract.Ref, comparison *config.ComparisonSettings) string {
	if comparison.Execution == nil {
		return "comparison_preview_only"
	}
	cfg := comparison.Execution
	if cfg.Unavailable {
		return "comparison_runtime_unavailable"
	}
	if ref == capability.ComparisonRef {
		return ""
	}
	reason := "generator_not_registered"
	for _, target := range comparison.Targets {
		if target.GeneratorSHA256 == "" {
			continue
		}
		if !cfg.DisabledGenerators[target.GeneratorSHA256] {
			return ""
		}
		reason = "generator_unavailable"
	}
	return reason
}

// RefreshRetry revalidates the frozen execution before issuing a new plan reference.
func (p retryPreview) RefreshRetry(ctx context.Context, run, id string) (planner.Snapshot, error) {
	var source planner.Snapshot
	ref, err := p.freezer.Preview(ctx, func(ctx context.Context) (contract.Ref, planner.Execution, error) {
		var err error
		source, err = p.runs.RetrySource(ctx, run, id)
		if err == nil {
			err = requireExecutable(source.Execution)
		}
		if err == nil && !p.canExecute(source.Execution) {
			err = runtime.ErrUnsupportedPlan
		}
		if err == nil {
			err = p.check(ctx, source)
		}
		return source.Scenario, source.Execution, err
	})
	source.PlanRef = ref
	return source, err
}
