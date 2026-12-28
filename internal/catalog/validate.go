package catalog

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

var (
	idPattern      = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*$`)
	versionPattern = regexp.MustCompile(`^v[1-9][0-9]*([.][0-9]+)*$`)
)

func validateCapability(entry declaration[contract.Capability], registry Registry) error {
	value := entry.value
	if value.Kind != "Capability" {
		return fieldError(entry.path, "kind", "must be Capability")
	}
	if err := validateRef(entry.path, "metadata", value.Metadata.ID, value.Metadata.Version); err != nil {
		return err
	}
	if strings.TrimSpace(value.Metadata.Name) == "" {
		return fieldError(entry.path, "metadata.name", "is required")
	}
	if !idPattern.MatchString(value.Metadata.Category) {
		return fieldError(entry.path, "metadata.category", "invalid primary category")
	}
	if !slices.Contains(registry.Adapters, value.Spec.Adapter) {
		return fieldError(entry.path, "spec.adapter", "adapter is not registered")
	}
	if !idPattern.MatchString(value.Spec.TargetKind) {
		return fieldError(entry.path, "spec.targetKind", "invalid or missing target type")
	}
	if err := validateActions(entry.path, "spec.requiredActions", value.Spec.RequiredActions); err != nil {
		return err
	}
	if err := validateParameters(entry); err != nil {
		return err
	}
	if err := validateSlots(entry.path, "spec.inputs", value.Spec.Inputs, registry.DataTypes); err != nil {
		return err
	}
	return validateSlots(entry.path, "spec.outputs", value.Spec.Outputs, registry.DataTypes)
}

func validateProvider(entry declaration[contract.Provider], registry Registry) error {
	value := entry.value
	if value.Kind != "Provider" {
		return fieldError(entry.path, "kind", "must be Provider")
	}
	if err := validateRef(entry.path, "metadata", value.Metadata.ID, value.Metadata.Version); err != nil {
		return err
	}
	if !slices.Contains(registry.Providers, value.Spec.Implementation) {
		return fieldError(entry.path, "spec.implementation", "provider is not registered")
	}
	if !slices.Contains(registry.Executors, value.Spec.Executor) {
		return fieldError(entry.path, "spec.executor", "executor is not registered")
	}
	if len(value.Spec.Supports) == 0 {
		return fieldError(entry.path, "spec.supports", "requires a capability version")
	}
	if len(value.Spec.Operations) == 0 {
		return fieldError(entry.path, "spec.operations", "requires an operation")
	}
	return validateActions(entry.path, "spec.operations", value.Spec.Operations)
}

func (c *Catalog) validateBindings(capabilities []declaration[contract.Capability], providers []declaration[contract.Provider]) error {
	for _, entry := range providers {
		seen := make(map[contract.Ref]bool)
		for i, supported := range entry.value.Spec.Supports {
			field := fmt.Sprintf("spec.supports[%d]", i)
			ref := contract.Ref{ID: supported.Capability, Version: supported.Version}
			capability, ok := c.capabilities[ref]
			if !ok || seen[ref] {
				return fieldError(entry.path, field, fmt.Sprintf("missing or repeated capability %s@%s", ref.ID, ref.Version))
			}
			seen[ref] = true
			for _, required := range capability.value.Spec.RequiredActions {
				if !slices.Contains(entry.value.Spec.Operations, required) {
					return fieldError(entry.path, "spec.operations", fmt.Sprintf("missing %s required by %s@%s", required, ref.ID, ref.Version))
				}
			}
		}
	}
	for _, entry := range capabilities {
		ref := entry.value.Spec.DefaultProvider
		if ref == nil {
			continue
		}
		provider, ok := c.providers[*ref]
		meta := entry.value.Metadata
		wanted := contract.CapabilitySupport{Capability: meta.ID, Version: meta.Version}
		if !ok || !slices.Contains(provider.value.Spec.Supports, wanted) {
			return fieldError(entry.path, "spec.defaultProvider", fmt.Sprintf("%s@%s does not support %s@%s", ref.ID, ref.Version, meta.ID, meta.Version))
		}
	}
	return nil
}

func validateRef(path, field, id, version string) error {
	if !idPattern.MatchString(id) {
		return fieldError(path, field+".id", "invalid identifier")
	}
	if !versionPattern.MatchString(version) {
		return fieldError(path, field+".version", "invalid version")
	}
	return nil
}

func validateActions(path, field string, actions []contract.Action) error {
	seen := make(map[contract.Action]bool, len(actions))
	for _, action := range actions {
		switch action {
		case contract.ActionStart, contract.ActionInspect, contract.ActionStop, contract.ActionCollect, contract.ActionCleanup:
		default:
			return fieldError(path, field, fmt.Sprintf("unknown action %q", action))
		}
		if seen[action] {
			return fieldError(path, field, fmt.Sprintf("duplicate action %q", action))
		}
		seen[action] = true
	}
	return nil
}

func validateSlots(path, field string, slots []contract.Slot, types []contract.Ref) error {
	seen := make(map[string]bool, len(slots))
	for i, slot := range slots {
		item := fmt.Sprintf("%s[%d]", field, i)
		if strings.TrimSpace(slot.Name) == "" || seen[slot.Name] {
			return fieldError(path, item+".name", "missing or repeated slot name")
		}
		seen[slot.Name] = true
		if !slices.Contains(types, contract.Ref{ID: slot.Type, Version: slot.Version}) {
			return fieldError(path, item+".type", fmt.Sprintf("unknown data type %s@%s", slot.Type, slot.Version))
		}
	}
	return nil
}

func validateParameters(entry declaration[contract.Capability]) error {
	for name, param := range entry.value.Spec.Parameters {
		if err := validateParameter(entry.path, "spec.parameters."+name, param); err != nil {
			return err
		}
	}
	return nil
}

func validateParameter(path, field string, param contract.Parameter) error {
	numeric := param.Type == "number" || param.Type == "integer"
	switch param.Type {
	case "integer", "number", "boolean", "string", "array", "object":
	default:
		return fieldError(path, field+".type", "unknown parameter type")
	}
	for _, bound := range []*float64{param.Minimum, param.Maximum} {
		if bound != nil && (!numeric || math.IsNaN(*bound) || math.IsInf(*bound, 0)) {
			return fieldError(path, field, "bounds must be finite and apply only to numeric parameters")
		}
	}
	if param.Minimum != nil && param.Maximum != nil && *param.Minimum > *param.Maximum {
		return fieldError(path, field, "minimum exceeds maximum")
	}
	if param.Default == nil {
		return nil
	}
	if numeric {
		if !validNumericDefault(param) {
			return fieldError(path, field+".default", "default does not satisfy numeric type and bounds")
		}
		return nil
	}
	if !matchesDefault(param.Type, param.Default) {
		return fieldError(path, field+".default", "default does not match parameter type")
	}
	return nil
}

// Compare the decimal values Planner will receive. Converting a YAML integer
// to float64 first can round an out-of-range default onto the bound.
func validNumericDefault(param contract.Parameter) bool {
	switch param.Default.(type) {
	case int, int64, uint64:
	case float64:
		if param.Type == "integer" {
			return false
		}
	default:
		return false
	}
	decimal := func(n any) *big.Rat {
		// Inputs are fixed-size YAML numbers. Non-finite floats are not JSON.
		data, err := json.Marshal(n)
		if err != nil {
			return nil
		}
		r, _ := new(big.Rat).SetString(string(data))
		return r
	}
	value := decimal(param.Default)
	// validateParameter has already checked that both bounds are finite.
	return value != nil &&
		(param.Minimum == nil || value.Cmp(decimal(*param.Minimum)) >= 0) &&
		(param.Maximum == nil || value.Cmp(decimal(*param.Maximum)) <= 0)
}

func matchesDefault(kind string, value any) bool {
	switch kind {
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "object":
		if _, ok := value.(map[string]any); !ok {
			return false
		}
		// Reject unusable nested YAML values before serving the catalog or freezing a plan.
		_, err := json.Marshal(value)
		return err == nil
	case "array":
		items, ok := value.([]any)
		if !ok {
			return false
		}
		for _, item := range items {
			switch item.(type) {
			case string, bool, int, int64, uint64:
			case float64:
				number := item.(float64)
				if math.IsNaN(number) || math.IsInf(number, 0) {
					return false
				}
			default:
				return false
			}
		}
		return true
	default:
		return false
	}
}

func fieldError(path, field, detail string) error {
	return fmt.Errorf("%s: %s: %s", path, field, detail)
}
