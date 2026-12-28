package planner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// SelectionBasis records how the actual binding was selected.
type SelectionBasis string

const (
	// ExplicitProvider is the exact version requested by the scene.
	ExplicitProvider SelectionBasis = "explicit"
	// DefaultProvider is the version declared as the capability default.
	DefaultProvider SelectionBasis = "default"
	// UniqueProvider is the sole candidate meeting the step's requirements.
	UniqueProvider SelectionBasis = "unique"
)

// Binding records the declaration resolved at preview time and its selection basis.
type Binding struct {
	Provider contract.Provider
	Basis    SelectionBasis
}

// ResolveProvider resolves the declaration for one expanded step. The check
// must validate the candidate against the effective target, parameters and
// output phase requirements using only the current preview inputs.
func ResolveProvider(directory *catalog.Catalog, step scenario.Step, check func(contract.Provider) error) (Binding, error) {
	capability, ok := directory.Capability(step.Capability)
	if !ok {
		return Binding{}, &RelationshipError{step.ID, "capability", "unknown capability version"}
	}
	if check == nil {
		return Binding{}, errors.New("resolve provider: missing candidate validator")
	}
	validate := func(provider contract.Provider) error {
		if err := checkProviderStart(step.Capability, provider); err != nil {
			return err
		}
		return check(provider)
	}

	if step.Provider != (contract.Ref{}) {
		return resolveExact(directory, step.ID, step.Provider, ExplicitProvider, validate)
	}
	if capability.Spec.DefaultProvider != nil {
		return resolveExact(directory, step.ID, *capability.Spec.DefaultProvider, DefaultProvider, validate)
	}

	var matches []contract.Provider
	var rejected []string
	for _, candidate := range directory.ProvidersFor(step.Capability) {
		if err := validate(candidate); err != nil {
			if interrupted(err) {
				return Binding{}, err
			}
			rejected = append(rejected, bindingName(candidate.Metadata)+" ("+err.Error()+")")
			continue
		}
		matches = append(matches, candidate)
	}
	switch len(matches) {
	case 0:
		if len(rejected) == 0 {
			return Binding{}, &RelationshipError{step.ID, "provider", "no eligible provider (no registered provider for capability version)"}
		}
		detail := "no eligible provider (" + strings.Join(rejected, "; ") + ")"
		return Binding{}, &RelationshipError{step.ID, "provider", detail}
	case 1:
		return Binding{Provider: matches[0], Basis: UniqueProvider}, nil
	default:
		names := make([]string, 0, len(matches))
		for _, candidate := range matches {
			names = append(names, bindingName(candidate.Metadata))
		}
		return Binding{}, &RelationshipError{step.ID, "provider", "specify one of " + strings.Join(names, ", ")}
	}
}

func resolveExact(directory *catalog.Catalog, step string, ref contract.Ref, basis SelectionBasis, validate func(contract.Provider) error) (Binding, error) {
	provider, ok := directory.Provider(ref)
	name := bindingName(ref)
	if !ok {
		return Binding{}, &RelationshipError{step, "provider", "unknown binding " + name}
	}
	if err := validate(provider); err != nil {
		if interrupted(err) {
			return Binding{}, err
		}
		// An exact provider can reject a specific scenario field. Retain that path
		// through the candidate assessment wrapper so the client can correct it.
		var field *scenario.FieldError
		if errors.As(err, &field) {
			return Binding{}, &RelationshipError{Step: step, Field: field.Field, Detail: field.Detail}
		}
		return Binding{}, &RelationshipError{step, "provider", name + " rejected (" + err.Error() + ")"}
	}
	return Binding{Provider: provider, Basis: basis}, nil
}

// An interrupted assessment does not establish candidate ineligibility.
func interrupted(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func bindingName(ref contract.Ref) string { return ref.ID + "@" + ref.Version }

func checkProviderStart(ref contract.Ref, provider contract.Provider) error {
	supported := contract.CapabilitySupport{Capability: ref.ID, Version: ref.Version}
	if !slices.Contains(provider.Spec.Supports, supported) {
		return errors.New("binding does not support the capability version")
	}
	if provider.Spec.StartupDisabledReason != "" {
		return fmt.Errorf("new starts disabled (%s)", provider.Spec.StartupDisabledReason)
	}
	return nil
}

// FrozenProvider checks the pinned declaration without resolving a new default.
func FrozenProvider(directory *catalog.Catalog, step ExecutionStep) (contract.Provider, error) {
	invalid := func(field, detail string) (contract.Provider, error) {
		return contract.Provider{}, &RelationshipError{Step: step.ID, Field: field, Detail: detail}
	}
	capability, ok := directory.Capability(step.Capability)
	if !ok || capability.Spec.Adapter != step.AdapterContract.ID {
		return invalid("capability", "original capability or adapter unavailable")
	}
	provider, ok := directory.Provider(step.Binding.Provider)
	if !ok {
		return invalid("provider", "original provider version unavailable")
	}
	if err := checkProviderStart(step.Capability, provider); err != nil {
		return invalid("provider", err.Error())
	}
	if err := checkFrozenParameters(step, capability.Spec.Parameters); err != nil {
		return contract.Provider{}, err
	}
	return provider, nil
}
