// Package scenario defines user-editable V3 scenario versions.
package scenario

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Ref identifies one version of a scenario, capability, tool or artifact.
type Ref = contract.Ref

// DataType identifies the schema and units of an input or output.
type DataType struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Unit    string `json:"unit,omitempty"`
}

// Gate names the condition a predecessor must meet.
type Gate string

const (
	// AfterSuccess waits for the predecessor's success conditions.
	AfterSuccess Gate = "after_success"
	// AfterTerminal waits for the original operation and necessary cleanup.
	AfterTerminal Gate = "after_terminal"
	// WhenReady waits until the predecessor is ready.
	WhenReady Gate = "when_ready"
	// WhileRunning requires readiness and continued operation during the dependent step.
	WhileRunning Gate = "while_running"
)

// Dependency links a step to a predecessor and its required condition.
type Dependency struct {
	Step string `json:"step"`
	Gate Gate   `json:"gate"`
}

// Source selects either an immutable artifact or an output produced by this run.
type Source struct {
	Coverage *contract.DatasetRequirement `json:"coverage,omitempty"`
	Artifact *Ref                         `json:"artifact,omitempty"`
	Step     string                       `json:"step,omitempty"`
	Output   string                       `json:"output,omitempty"`
}

// Step is the configuration of one invocation of a reusable capability.
type Step struct {
	Origin       *Origin                    `json:"origin,omitempty"`
	ID           string                     `json:"id"`
	Capability   Ref                        `json:"capability"`
	Provider     Ref                        `json:"provider"`
	Target       string                     `json:"target"`
	Parameters   map[string]json.RawMessage `json:"parameters,omitempty"`
	Inputs       map[string]Source          `json:"inputs,omitempty"`
	StopAfter    *Dependency                `json:"stop_after,omitempty"`
	Dependencies []Dependency               `json:"dependencies,omitempty"`
}

// ModelBudget specifies the Run ceiling and the step identities reserved together.
type ModelBudget struct {
	Limit int64       `json:"limit"`
	Pairs []ModelPair `json:"pairs,omitempty"`
}

// ModelPair identifies one repetition by its two distinct frozen step keys.
type ModelPair struct {
	Task   *contract.Ref `json:"task,omitempty"`
	Repeat int           `json:"repeat,omitempty"`
	A      string        `json:"a"`
	B      string        `json:"b"`
}

// Definition is a versioned scenario configuration. Its steps need not be in execution order.
type Definition struct {
	Reset       *ResetRequest              `json:"reset,omitempty"`
	Ref         Ref                        `json:"ref"`
	ProjectID   string                     `json:"project_id"`
	Name        string                     `json:"name"`
	Purpose     string                     `json:"purpose,omitempty"`
	Variables   map[string]json.RawMessage `json:"variables,omitempty"`
	Assertions  []json.RawMessage          `json:"assertions,omitempty"`
	From        *Ref                       `json:"from,omitempty"`
	FromRunID   string                     `json:"from_run_id,omitempty"`
	BudgetMS    *int64                     `json:"budget_ms,omitempty"`
	ModelBudget *ModelBudget               `json:"model_budget,omitempty"`
	Steps       []Step                     `json:"steps"`
}

// ValidateProject checks the local association. Infra owns the project record.
func (d Definition) ValidateProject() error {
	if strings.TrimSpace(d.ProjectID) == "" {
		return fmt.Errorf("project_id: required")
	}
	if strings.TrimSpace(d.ProjectID) != d.ProjectID {
		return fmt.Errorf("project_id: leading or trailing whitespace")
	}
	return nil
}

// Copy creates an independent configuration under the same project.
func (d Definition) Copy(ref Ref) (Definition, error) {
	return d.CopyToProject(ref, d.ProjectID)
}

// CopyToProject creates an independent configuration under an explicit project ID.
func (d Definition) CopyToProject(ref Ref, projectID string) (Definition, error) {
	if !d.Ref.Valid() || !ref.Valid() || ref.ID == d.Ref.ID {
		return Definition{}, fmt.Errorf("copy scenario: source and destination must be distinct scenarios with versions")
	}
	destination := Definition{ProjectID: projectID}
	if err := destination.ValidateProject(); err != nil {
		return Definition{}, fmt.Errorf("copy scenario: %w", err)
	}
	body, err := json.Marshal(d)
	if err != nil {
		return Definition{}, fmt.Errorf("encode source scenario: %w", err)
	}
	var result Definition
	if err := json.Unmarshal(body, &result); err != nil {
		return Definition{}, fmt.Errorf("decode scenario copy: %w", err)
	}
	// A configuration copy points only to its direct source. A Run copy
	// must explicitly supply its own verified Run and scenario pair.
	result.Ref, result.From, result.FromRunID = ref, &d.Ref, ""
	result.ProjectID = projectID
	if projectID != d.ProjectID {
		// A different project must explicitly select its own approved target.
		result.Reset = nil
	}
	return result, nil
}

// ResetRequest identifies a single, explicitly selected recovery scope.
// A target selection, observation or load sample alone never requests a reset.
type ResetRequest struct {
	Step     string `json:"step"`
	Target   Ref    `json:"target"`
	Machine  Ref    `json:"machine"`
	Scope    Ref    `json:"scope"`
	Approval Ref    `json:"approval"`
}

func (r ResetRequest) validate(steps []Step) error {
	if !r.Machine.Valid() || !r.Target.Valid() || !r.Scope.Valid() || !r.Approval.Valid() {
		return &FieldError{"reset", "exact target, machine, scope and approval versions required"}
	}
	for _, s := range steps {
		if s.ID == r.Step && s.Target == r.Target.ID {
			return nil
		}
	}
	return &FieldError{"reset.step", "reset must select a step using the specified target"}
}
