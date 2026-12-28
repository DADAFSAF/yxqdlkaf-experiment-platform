package scenario

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

var (
	// ErrRevisionConflict means the saved edit base was already superseded.
	ErrRevisionConflict = errors.New("scenario revision base conflicts with saved history")
	// ErrProjectChange requires copying a scenario to a different project.
	ErrProjectChange = errors.New("scenario project can only change through a copy")
)

// FieldError points to an invalid field in the saved draft.
type FieldError struct{ Field, Detail string }

func (e *FieldError) Error() string { return e.Field + ": " + e.Detail }

// Version is the persisted, immutable configuration and its original metadata.
type Version struct {
	Definition  Definition `json:"configuration"`
	Digest      string     `json:"digest"`
	BaseVersion string     `json:"base_version,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// Store provides the append-only scenario version contract.
type Store interface {
	Append(context.Context, Definition, string, string) (Version, error)
	FindVersion(context.Context, Ref) (Version, error)
	Head(context.Context, string) (Ref, error)
	RunMatchesScenario(context.Context, string, Ref) (bool, error)
}

// Service resolves copy and revision lineage before appending a configuration.
type Service struct {
	Store             Store
	MapStepReferences map[Ref]StepReferenceMapper
}

// StepReferenceMapper rewrites capability-specific references on a private draft.
// Resolve returns an empty key when the source was omitted without a connection.
type StepReferenceMapper func(parameters map[string]json.RawMessage, resolve func(string, Gate) string) error

// Create saves a new scenario or a complete edited copy of an exact saved version.
func (s Service) Create(ctx context.Context, draft Definition, source string) (Version, error) {
	if draft.Ref != (Ref{}) {
		return Version{}, &FieldError{"ref", "new scenario identity is assigned by the service"}
	}
	if draft.FromRunID != "" {
		if draft.From == nil || !draft.From.Valid() || !common.ValidIdentifier(draft.FromRunID) {
			return Version{}, &FieldError{"from_run_id", "an exact source scenario and Run ID are required"}
		}
		matches, err := s.Store.RunMatchesScenario(ctx, draft.FromRunID, *draft.From)
		if err != nil {
			return Version{}, err
		}
		if !matches {
			return Version{}, &FieldError{"from_run_id", "Run does not belong to the source scenario version"}
		}
	}
	var prior []Step
	if draft.From != nil {
		if !draft.From.Valid() {
			return Version{}, &FieldError{"from", "an exact saved version is required"}
		}
		sourceVersion, err := s.Store.FindVersion(ctx, *draft.From)
		if err != nil {
			return Version{}, err
		}
		original := sourceVersion.Definition
		prior = original.Steps
		if draft.ProjectID != original.ProjectID && original.Reset != nil && draft.Reset != nil &&
			draft.Reset.Approval == original.Reset.Approval {
			return Version{}, &FieldError{"reset.approval", "cannot carry the original reset approval into a different project"}
		}
	}
	draft.Ref = Ref{ID: newID(), Version: "v1"}
	return s.save(ctx, draft, "", source, prior)
}

// Revise appends a new version in the same project and preserves the copy source.
func (s Service) Revise(ctx context.Context, id, baseVersion string, draft Definition, source string) (Version, error) {
	if !common.ValidIdentifier(id) || !common.ValidIdentifier(baseVersion) {
		return Version{}, &FieldError{"base_version", "a scenario and exact editing base are required"}
	}
	if draft.Ref != (Ref{}) || draft.From != nil || draft.FromRunID != "" {
		return Version{}, &FieldError{"ref", "revision identity and lineage come from the saved base"}
	}
	base, err := s.Store.FindVersion(ctx, Ref{ID: id, Version: baseVersion})
	if err != nil {
		return Version{}, err
	}
	if draft.ProjectID != base.Definition.ProjectID {
		return Version{}, ErrProjectChange
	}
	draft.Ref = Ref{ID: id, Version: newID()}
	draft.From = base.Definition.From
	draft.FromRunID = base.Definition.FromRunID
	return s.save(ctx, draft, baseVersion, source, base.Definition.Steps)
}

func (s Service) save(ctx context.Context, definition Definition, baseVersion, source string, prior []Step) (Version, error) {
	if err := definition.ValidateDraft(); err != nil {
		return Version{}, err
	}
	if err := rejectRetiredSteps(definition.Steps); err != nil {
		return Version{}, err
	}
	if err := s.validateStepReferences(definition.Steps); err != nil {
		return Version{}, err
	}
	if err := s.verifyOrigins(ctx, definition, prior); err != nil {
		return Version{}, err
	}
	return s.Store.Append(ctx, definition, baseVersion, source)
}

// Apply the retirement policy to the proposed steps only. Historical
// versions remain readable and can supply unaffected steps to a new draft.
func rejectRetiredSteps(steps []Step) error {
	for i, step := range steps {
		if contract.RetiredCapability(step.Capability.ID) {
			return &FieldError{fmt.Sprintf("steps[%d].capability", i), "retired capability is available only in history"}
		}
		if contract.RetiredProvider(step.Provider.ID) {
			return &FieldError{fmt.Sprintf("steps[%d].provider", i), "retired tool is available only in history"}
		}
	}
	return nil
}

// ValidateDraft checks references local to a saved configuration. Binding
// feasibility and tool-specific parameters are validated later during preview.
func (d Definition) ValidateDraft() error {
	if d.BudgetMS != nil && !common.ValidBudgetMS(*d.BudgetMS) {
		return &FieldError{"budget_ms", fmt.Sprintf("must be between 1 and %d milliseconds", common.MaxBudgetMS)}
	}
	if d.ModelBudget != nil && d.ModelBudget.Limit < 0 {
		return &FieldError{"model_budget", "limit cannot be negative"}
	}
	if err := d.ValidateProject(); err != nil {
		return &FieldError{"project_id", "a non-empty identifier without outer whitespace is required"}
	}
	if strings.TrimSpace(d.Name) == "" {
		return &FieldError{"name", "required"}
	}
	if len(d.Steps) == 0 {
		return &FieldError{"steps", "at least one step is required"}
	}
	keys := make(map[string]bool, len(d.Steps))
	for i, step := range d.Steps {
		field := fmt.Sprintf("steps[%d]", i)
		if !common.ValidIdentifier(step.ID) || keys[step.ID] {
			return &FieldError{field + ".id", "missing, repeated or untrimmed step key"}
		}
		keys[step.ID] = true
		if step.Target != "" && !common.ValidIdentifier(step.Target) {
			return &FieldError{field + ".target", "expected an exact target identifier"}
		}
		if !step.Capability.Valid() || step.Provider != (Ref{}) && !step.Provider.Valid() {
			return &FieldError{field, "capability and any explicit provider require exact versions"}
		}
	}
	if d.Reset != nil {
		if err := d.Reset.validate(d.Steps); err != nil {
			return err
		}
	}
	for i, step := range d.Steps {
		if err := validateReferences(i, step, keys); err != nil {
			return err
		}
	}
	return nil
}

func validateReferences(i int, step Step, keys map[string]bool) error {
	field := fmt.Sprintf("steps[%d]", i)
	for name, input := range step.Inputs {
		inputField := field + ".inputs." + name
		if !common.ValidIdentifier(name) {
			return &FieldError{inputField, "input slot name is required"}
		}
		if input.Artifact != nil {
			if !input.Artifact.Valid() || input.Step != "" || input.Output != "" {
				return &FieldError{inputField, "choose one exact artifact or one producer output"}
			}
			continue
		}
		if !keys[input.Step] || input.Step == step.ID || !common.ValidIdentifier(input.Output) {
			return &FieldError{inputField, "unknown producer step or missing named output"}
		}
	}
	for j, dep := range step.Dependencies {
		if !keys[dep.Step] || dep.Step == step.ID || !validGate(dep.Gate) {
			return &FieldError{fmt.Sprintf("%s.dependencies[%d]", field, j), "unknown predecessor or condition"}
		}
	}
	if stop := step.StopAfter; stop != nil &&
		(!keys[stop.Step] || stop.Step == step.ID || !validGate(stop.Gate) || stop.Gate == WhileRunning) {
		return &FieldError{field + ".stop_after", "normal stop requires a different step and discrete condition"}
	}
	return nil
}

func validGate(gate Gate) bool {
	switch gate {
	case AfterSuccess, AfterTerminal, WhenReady, WhileRunning:
		return true
	default:
		return false
	}
}

func newID() string {
	var value [16]byte
	rand.Read(value[:])
	return hex.EncodeToString(value[:])
}

func (s Service) validateStepReferences(steps []Step) error {
	for _, step := range steps {
		mapper := s.MapStepReferences[step.Capability]
		if mapper == nil {
			continue
		}
		if err := mapper(maps.Clone(step.Parameters), func(id string, gate Gate) string {
			if slices.Contains(step.Dependencies, Dependency{Step: id, Gate: gate}) {
				return id
			}
			return ""
		}); err != nil {
			return err
		}
	}
	return nil
}
