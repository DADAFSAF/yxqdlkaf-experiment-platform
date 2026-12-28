// Package contract defines the shared declarations used to discover and bind capabilities.
package contract

import "github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"

// Ref identifies one version of a declared object.
type Ref struct {
	ID      string `json:"id" yaml:"id"`
	Version string `json:"version" yaml:"version"`
}

// Valid reports whether both components are exact identifiers.
func (r Ref) Valid() bool { return common.ValidIdentifier(r.ID) && common.ValidIdentifier(r.Version) }

// Capability declares a reusable operation and its data contract.
type Capability struct {
	Kind     string             `json:"kind" yaml:"kind"`
	Metadata CapabilityMetadata `json:"metadata" yaml:"metadata"`
	Spec     CapabilitySpec     `json:"spec" yaml:"spec"`
}

// CapabilityMetadata is used to find a capability and retain its exact identity.
type CapabilityMetadata struct {
	Recommended bool     `json:"recommended,omitempty" yaml:"recommended,omitempty"`
	ID          string   `json:"id" yaml:"id"`
	Version     string   `json:"version" yaml:"version"`
	Name        string   `json:"name" yaml:"name"`
	Description string   `json:"description,omitempty" yaml:"description"`
	Category    string   `json:"category" yaml:"category"`
	Tags        []string `json:"tags" yaml:"tags"`
}

// CapabilitySpec defines what a capability requires and produces.
type CapabilitySpec struct {
	Adapter         string               `json:"adapter" yaml:"adapter"`
	DefaultProvider *Ref                 `json:"defaultProvider,omitempty" yaml:"defaultProvider"`
	TargetKind      string               `json:"targetKind" yaml:"targetKind"`
	Parameters      map[string]Parameter `json:"parameters" yaml:"parameters"`
	Inputs          []Slot               `json:"inputs" yaml:"inputs"`
	Outputs         []Slot               `json:"outputs" yaml:"outputs"`
	RequiredActions []Action             `json:"requiredActions" yaml:"requiredActions"`
}

// Parameter declares supported values in the capability's own units.
type Parameter struct {
	AllowOverride bool     `json:"allowOverride" yaml:"allowOverride"`
	Type          string   `json:"type" yaml:"type"`
	Unit          string   `json:"unit,omitempty" yaml:"unit"`
	Required      bool     `json:"required" yaml:"required"`
	Minimum       *float64 `json:"minimum,omitempty" yaml:"minimum"`
	Maximum       *float64 `json:"maximum,omitempty" yaml:"maximum"`
	Default       any      `json:"default,omitempty" yaml:"default"`
}

// Slot identifies a typed input or output.
type Slot struct {
	Optional bool   `json:"optional,omitempty" yaml:"optional,omitempty"`
	Name     string `json:"name" yaml:"name"`
	Type     string `json:"type" yaml:"type"`
	Version  string `json:"version" yaml:"version"`
}

// Provider declares a registered tool binding.
type Provider struct {
	Kind     string       `json:"kind" yaml:"kind"`
	Metadata Ref          `json:"metadata" yaml:"metadata"`
	Spec     ProviderSpec `json:"spec" yaml:"spec"`
}

// ProviderSpec describes a tool's operations and execution binding.
type ProviderSpec struct {
	Implementation        string              `json:"implementation" yaml:"implementation"`
	Supports              []CapabilitySupport `json:"supports" yaml:"supports"`
	Operations            []Action            `json:"operations" yaml:"operations"`
	Executor              string              `json:"executor" yaml:"executor"`
	StartupDisabledReason string              `json:"startupDisabledReason,omitempty" yaml:"startupDisabledReason"`
}

// CapabilitySupport identifies one capability version supported by a provider.
type CapabilitySupport struct {
	Capability string `json:"capability" yaml:"capability"`
	Version    string `json:"version" yaml:"version"`
}

// Action identifies a tool operation.
type Action string

const (
	ActionStart   Action = "start"
	ActionInspect Action = "inspect"
	ActionStop    Action = "stop"
	ActionCollect Action = "collect"
	ActionCleanup Action = "cleanup"
)
