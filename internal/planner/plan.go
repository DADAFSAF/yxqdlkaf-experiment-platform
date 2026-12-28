package planner

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// TargetIdentity identifies the registered resource being affected or hosting execution.
type TargetIdentity struct {
	Authority  string `json:"authority"`
	ResourceID string `json:"resource_id"`
	Revision   string `json:"revision"`
}

func (t TargetIdentity) valid() bool {
	return t.Authority != "" && t.ResourceID != "" && t.Revision != ""
}

// ExecutionBinding records the resolved implementations and their release identities.
type ExecutionBinding struct {
	ScoreFrom              *ScoreSource                `json:"score_from,omitempty"`
	EnvironmentSHA256      string                      `json:"environment_sha256,omitempty"`
	Readiness              string                      `json:"readiness,omitempty"`
	Comparison             *contract.ComparisonProfile `json:"comparison,omitempty"`
	RecordAssertion        *contract.RecordAssertion   `json:"record_assertion,omitempty"`
	SupportArtifactSHA256  string                      `json:"support_artifact_sha256,omitempty"`
	Provider               contract.Ref                `json:"provider"`
	ProviderImplementation contract.Ref                `json:"provider_implementation"`
	ExecutorImplementation contract.Ref                `json:"executor_implementation"`
	ContractDigest         string                      `json:"contract_digest"`
	ExecutionMode          string                      `json:"execution_mode"`
	Location               TargetIdentity              `json:"location"`
	ToolArtifactSHA256     string                      `json:"tool_artifact_sha256,omitempty"`
	RemoteIdentity         *TargetIdentity             `json:"remote_identity,omitempty"`
	InspectOnly            bool                        `json:"inspect_only,omitempty"`
	HandleScope            string                      `json:"handle_scope,omitempty"`
}

// FrozenParameter contains the effective value and deployment constraints.
type FrozenParameter struct {
	Value      json.RawMessage `json:"value"`
	Unit       string          `json:"unit,omitempty"`
	HardBounds ParameterBounds `json:"hard_bounds,omitzero"`
}

// StepResources lists additional pinned identities allowed in public plan views.
// Credentials, endpoints and executable content stay in private bindings.
type StepResources struct {
	Machine           TargetIdentity `json:"machine"`
	ResetScope        TargetIdentity `json:"reset_scope"`
	ObservationSource TargetIdentity `json:"observation_source"`
	Tool              contract.Ref   `json:"tool"`
	Script            contract.Ref   `json:"script"`
}

// ExecutionStep freezes one invocation. Origin and Basis describe its provenance.
// Inputs use exact artifact versions or named outputs of this plan.
type ExecutionStep struct {
	Basis           SelectionBasis             `json:"basis,omitempty"`
	Origin          *scenario.Origin           `json:"origin,omitempty"`
	Resources       *StepResources             `json:"resources,omitempty"`
	Limits          map[string]int64           `json:"limits,omitempty"`
	Parameters      map[string]FrozenParameter `json:"parameters,omitempty"`
	ID              string                     `json:"id"`
	Capability      contract.Ref               `json:"capability"`
	AdapterContract contract.Ref               `json:"adapter_contract"`
	Target          TargetIdentity             `json:"target"`
	Binding         ExecutionBinding           `json:"binding"`
	BudgetMS        int64                      `json:"budget_ms"`
	Inputs          map[string]scenario.Source `json:"inputs,omitempty"`
	Outputs         map[string]Output          `json:"outputs,omitempty"`
	Dependencies    []scenario.Dependency      `json:"dependencies,omitempty"`
	StopAfter       *scenario.Dependency       `json:"stop_after,omitempty"`
	Intent          json.RawMessage            `json:"intent"`
	Cleanup         json.RawMessage            `json:"cleanup,omitempty"`
}

// Eligibility is frozen and hashed. An absent value belongs to a legacy snapshot.
type Eligibility string

const (
	Executable  Eligibility = "executable"
	PreviewOnly Eligibility = "preview_only"
)

// Execution contains the versioned fields that participate in the execution digest.
// Steps retain their declared order. Rules hold execution constraints for this plan.
type Execution struct {
	EvaluationRule string          `json:"evaluation_rule,omitempty"`
	Eligibility    Eligibility     `json:"eligibility,omitempty"`
	Reset          *ResetPlan      `json:"reset,omitempty"`
	ModelBudget    *ModelBudget    `json:"model_budget,omitempty"`
	SchemaVersion  int             `json:"schema_version"`
	ProjectID      string          `json:"project_id"`
	BudgetMS       int64           `json:"budget_ms"`
	Steps          []ExecutionStep `json:"steps"`
	Rules          json.RawMessage `json:"rules,omitempty"`
}

// PlanSchemaVersion identifies the snapshot encoding supported by this Planner.
const PlanSchemaVersion = 1

// PlanRef is the identity and expected execution digest used at submission.
type PlanRef struct {
	ID         string `json:"plan_id"`
	Digest     string `json:"digest"`
	Generation string `json:"submission_generation"`
}

// Snapshot is a stored plan and its source metadata.
type Snapshot struct {
	PlanRef
	Scenario  contract.Ref `json:"scenario"`
	CreatedAt time.Time    `json:"created_at"`
	Execution Execution    `json:"execution"`
}

func validateExecution(execution Execution) error {
	if !common.ValidBudgetMS(execution.BudgetMS) {
		return &RelationshipError{Field: "budget_ms", Detail: fmt.Sprintf("must be between 1 and %d milliseconds", common.MaxBudgetMS)}
	}
	if execution.SchemaVersion != PlanSchemaVersion || len(execution.Steps) == 0 {
		return errors.New("invalid plan schema or empty steps")
	}
	if err := (scenario.Definition{ProjectID: execution.ProjectID}).ValidateProject(); err != nil {
		return err
	}
	steps := make([]scenario.Step, 0, len(execution.Steps))
	outputs := make(map[string]map[string]Output, len(execution.Steps))
	for _, step := range execution.Steps {
		if !common.ValidBudgetMS(step.BudgetMS) {
			return &RelationshipError{Step: step.ID, Field: "budget_ms", Detail: fmt.Sprintf("must be between 1 and %d milliseconds", common.MaxBudgetMS)}
		}
		if !step.Capability.Valid() || !step.AdapterContract.Valid() || !step.Target.valid() ||
			len(step.Intent) == 0 || string(step.Intent) == "null" {
			return fmt.Errorf("step %q has incomplete intent, capability or target", step.ID)
		}
		if refs := step.Resources; refs != nil && (!refs.Machine.valid() || !refs.ResetScope.valid() ||
			!refs.ObservationSource.valid() || !refs.Tool.Valid() || !refs.Script.Valid()) {
			return fmt.Errorf("step %q has incomplete deployment references", step.ID)
		}
		binding := step.Binding
		if !binding.Provider.Valid() || !binding.ProviderImplementation.Valid() ||
			!binding.ExecutorImplementation.Valid() || !validDigest(binding.ContractDigest) ||
			binding.ExecutionMode == "" || !binding.Location.valid() {
			return fmt.Errorf("step %q has incomplete execution binding", step.ID)
		}
		if binding.RemoteIdentity != nil {
			if !binding.RemoteIdentity.valid() || binding.HandleScope == "" {
				return fmt.Errorf("step %q has incomplete remote identity or handle scope", step.ID)
			}
		} else if !validDigest(binding.ToolArtifactSHA256) {
			return fmt.Errorf("step %q has no verifiable local artifact", step.ID)
		}
		steps = append(steps, scenario.Step{ID: step.ID, Dependencies: step.Dependencies, Inputs: step.Inputs, StopAfter: step.StopAfter})
		outputs[step.ID] = step.Outputs
	}
	if execution.Reset != nil {
		if err := execution.Reset.validate(execution); err != nil {
			return err
		}
	}
	if err := execution.ValidateModelBudget(); err != nil {
		return err
	}
	return ValidateRelationships(steps, outputs)
}
