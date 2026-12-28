package catalog

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// CheckCompatibility compares contracts by identity, independent of filenames or
// the currently installed tools. Retired versions are not rebound to successors.
func CheckCompatibility(before, after fs.FS) error {
	capabilities := compareDeclarations(before, after, "capabilities", func(c contract.Capability) contract.Ref {
		return contract.Ref{ID: c.Metadata.ID, Version: c.Metadata.Version}
	}, capabilityChanges, validateParameters)
	providers := compareDeclarations(before, after, "providers", func(p contract.Provider) contract.Ref { return p.Metadata }, providerChanges, nil)
	return errors.Join(capabilities, providers)
}

func compareDeclarations[T any](before, after fs.FS, dir string, ref func(T) contract.Ref, changes func(T, T) []string, validate func(declaration[T]) error) error {
	load := func(src fs.FS) (map[contract.Ref]declaration[T], error) {
		rows, err := readDeclarations[T](src, dir)
		if err != nil {
			return nil, err
		}
		items := map[contract.Ref]declaration[T]{}
		for _, row := range rows {
			if err := index(items, ref(row.value), row); err != nil {
				return nil, err
			}
		}
		return items, nil
	}
	old, err := load(before)
	if err != nil {
		return fmt.Errorf("read prior %s: %w", dir, err)
	}
	next, err := load(after)
	if err != nil {
		return err
	}
	var issues []string
	for id, item := range next {
		// Validate only the candidate. A version bump cannot make an invalid
		// default usable, and old declarations are never rewritten here.
		if validate != nil {
			if err := validate(item); err != nil {
				issues = append(issues, err.Error())
			}
		}
		if prior, exists := old[id]; exists {
			for _, field := range changes(prior.value, item.value) {
				issues = append(issues, fmt.Sprintf("%s: %s@%s incompatible spec.%s; publish a new contract version", item.path, id.ID, id.Version, field))
			}
		}
	}
	slices.Sort(issues)
	var failures []error
	for _, issue := range issues {
		failures = append(failures, errors.New(issue))
	}
	return errors.Join(failures...)
}

func capabilityChanges(old, next contract.Capability) []string {
	a, b := old.Spec, next.Spec
	var changed []string
	if a.TargetKind != b.TargetKind {
		changed = append(changed, "targetKind")
	}
	for name, prior := range a.Parameters {
		now, ok := b.Parameters[name]
		if !ok || prior.Unit != now.Unit || prior.Type != now.Type || prior.AllowOverride && !now.AllowOverride ||
			now.Minimum != nil && (prior.Minimum == nil || *now.Minimum > *prior.Minimum) ||
			now.Maximum != nil && (prior.Maximum == nil || *now.Maximum < *prior.Maximum) {
			changed = append(changed, "parameters."+name)
		}
	}
	for name, now := range b.Parameters {
		prior := a.Parameters[name]
		if now.Required && now.Default == nil && (!prior.Required || prior.Default != nil) {
			changed = append(changed, "parameters."+name+".required")
		}
	}
	changed = append(changed, slotChanges("inputs", a.Inputs, b.Inputs)...)
	changed = append(changed, slotChanges("outputs", a.Outputs, b.Outputs)...)
	actions := membership(b.RequiredActions)
	for _, action := range a.RequiredActions {
		if !actions[action] {
			changed = append(changed, "requiredActions."+string(action))
		}
	}
	return changed
}

func membership[T comparable](values []T) map[T]bool {
	set := make(map[T]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}

func slotChanges(field string, old, next []contract.Slot) []string {
	slots := make(map[string]contract.Slot, len(next))
	for _, slot := range next {
		slots[slot.Name] = slot
	}
	var changed []string
	for _, a := range old {
		b, found := slots[a.Name]
		if !found || a.Type != b.Type || a.Version != b.Version ||
			field == "inputs" && a.Optional && !b.Optional || field == "outputs" && !a.Optional && b.Optional {
			changed = append(changed, field+"."+a.Name)
		}
		delete(slots, a.Name)
	}
	if field == "inputs" {
		for name, added := range slots {
			if !added.Optional {
				changed = append(changed, field+"."+name)
			}
		}
	}
	return changed
}

func providerChanges(old, next contract.Provider) []string {
	var changed []string
	operations := membership(next.Spec.Operations)
	for _, op := range old.Spec.Operations {
		if !operations[op] {
			changed = append(changed, "operations."+string(op))
		}
	}
	supports := membership(next.Spec.Supports)
	for _, ref := range old.Spec.Supports {
		if !supports[ref] {
			changed = append(changed, "supports."+ref.Capability+"@"+ref.Version)
		}
	}
	return changed
}
