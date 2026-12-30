package bootstrap

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// LoadSampleLimit bounds both admission and the execution-side reader.
const LoadSampleLimit = 100_000_000

// Check both the registered target and the exact indexed input before freezing
// a plan. Admission and retry repeat this check on the frozen execution.
func loadTarget(d recordingDeployment, ctx context.Context, e planner.Execution, step planner.ExecutionStep) error {
	if d.load == nil || d.load.targets[step.Target.ResourceID].ProjectID != e.ProjectID {
		return targetError(step, "load target is not registered for this project")
	}
	if _, ok := step.Inputs["dataset"]; ok {
		if err := d.checkDatasetInputs(ctx, e, step, "dataset"); err != nil {
			return err
		}
	}
	index, ok := d.samples.(interface {
		FindLifecycle(context.Context, contract.Ref) (artifact.LifecycleRecord, error)
	})
	invalid := func() error {
		return &planner.RelationshipError{Step: step.ID, Field: "inputs.sample", Detail: "load dataset unavailable or changed for this project"}
	}
	if !ok {
		return invalid()
	}
	var intent capability.HTTPLoadIntent
	if json.Unmarshal(step.Intent, &intent) != nil {
		return invalid()
	}
	if err := d.checkProjectFiles(ctx, e.ProjectID, ".js", step, projectInputs{intent.Script, intent.Template, intent.MatchesTemplate}); err != nil {
		return err
	}
	rec, err := index.FindLifecycle(ctx, intent.Sample)
	return d.validateLoadSample(rec, err, intent, e.ProjectID, invalid)
}

func (d recordingDeployment) validateLoadSample(rec artifact.LifecycleRecord, err error, intent capability.HTTPLoadIntent, project string, invalid func() error) error {

	// A registration-only preview may precede upload. Existing files must
	// still match, and this exception never applies to executable bindings.
	if d.load.previewOnly && errors.Is(err, artifact.ErrNotIndexed) {
		return nil
	}
	if err != nil && !errors.Is(err, artifact.ErrNotIndexed) {
		return err
	}
	if err != nil || rec.Ref != intent.Sample || rec.State != artifact.Available || rec.ExpiredForNewUse || rec.ProjectID != project ||
		rec.Kind != (contract.Ref{ID: "load-dataset", Version: "v1"}) || rec.Body.SHA256 != intent.SampleSHA256 ||
		rec.Body.SizeBytes < 1 || rec.Body.SizeBytes > LoadSampleLimit {
		return invalid()
	}
	return nil
}
