// Package catalog loads and validates versioned capability and tool declarations.
package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"go.yaml.in/yaml/v3"
)

// Registry lists the implementations and slot contracts supplied by the caller.
// Only identities are needed to validate a catalog.
type Registry struct {
	Adapters  []string
	Providers []string
	Executors []string
	DataTypes []contract.Ref
}

// Catalog is the validated, immutable view of a set of declarations.
type Catalog struct {
	byImplementation map[string][]contract.Ref
	byCapability     map[contract.Ref][]contract.Ref
	capabilities     map[contract.Ref]declaration[contract.Capability]
	providers        map[contract.Ref]declaration[contract.Provider]
}

type declaration[T any] struct {
	path  string
	value T
}

// Load reads capabilities/ and providers/ from source and resolves their references.
func Load(source fs.FS, registry Registry) (*Catalog, error) {
	capabilityFiles, err := readDeclarations[contract.Capability](source, "capabilities")
	if err != nil {
		return nil, err
	}
	providerFiles, err := readDeclarations[contract.Provider](source, "providers")
	if err != nil {
		return nil, err
	}
	catalog := &Catalog{
		byImplementation: make(map[string][]contract.Ref), byCapability: make(map[contract.Ref][]contract.Ref),
		capabilities: make(map[contract.Ref]declaration[contract.Capability]),
		providers:    make(map[contract.Ref]declaration[contract.Provider]),
	}
	recommended := map[string]string{}
	for _, entry := range capabilityFiles {
		if entry.value.Metadata.Recommended {
			id := entry.value.Metadata.ID
			if prior, ok := recommended[id]; ok {
				return nil, fmt.Errorf("%s: metadata.recommended: duplicate recommendation for %s (also in %s)", entry.path, id, prior)
			}
			recommended[id] = entry.path
		}
		if err := validateCapability(entry, registry); err != nil {
			return nil, err
		}
		meta := entry.value.Metadata
		if err := index(catalog.capabilities, contract.Ref{ID: meta.ID, Version: meta.Version}, entry); err != nil {
			return nil, err
		}
	}
	for _, entry := range providerFiles {
		if err := validateProvider(entry, registry); err != nil {
			return nil, err
		}
		if err := index(catalog.providers, entry.value.Metadata, entry); err != nil {
			return nil, err
		}
	}
	if err := catalog.validateBindings(capabilityFiles, providerFiles); err != nil {
		return nil, err
	}
	for _, e := range providerFiles {
		p := e.value
		catalog.byImplementation[p.Spec.Implementation] = append(catalog.byImplementation[p.Spec.Implementation], p.Metadata)
		seen := map[contract.Ref]bool{}
		for _, s := range p.Spec.Supports {
			ref := contract.Ref{ID: s.Capability, Version: s.Version}
			if !seen[ref] {
				catalog.byCapability[ref] = append(catalog.byCapability[ref], p.Metadata)
				seen[ref] = true
			}
		}
	}
	return catalog, nil
}

func readDeclarations[T any](source fs.FS, dir string) ([]declaration[T], error) {
	files, err := fs.ReadDir(source, dir)
	if err != nil {
		return nil, fmt.Errorf("read catalog directory %s: %w", dir, err)
	}
	var declarations []declaration[T]
	for _, file := range files {
		if file.IsDir() || (!strings.HasSuffix(file.Name(), ".yaml") && !strings.HasSuffix(file.Name(), ".yml")) {
			continue
		}
		path := dir + "/" + file.Name()
		body, err := fs.ReadFile(source, path)
		if err != nil {
			return nil, fmt.Errorf("read declaration %s: %w", path, err)
		}
		var value T
		decoder := yaml.NewDecoder(bytes.NewReader(body))
		decoder.KnownFields(true)
		if err := decoder.Decode(&value); err != nil {
			return nil, fmt.Errorf("parse declaration %s: %w", path, err)
		}
		var extra yaml.Node
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s: expected exactly one YAML document", path)
		}
		declarations = append(declarations, declaration[T]{path: path, value: value})
	}
	if len(declarations) == 0 {
		return nil, fmt.Errorf("%s: no declarations", dir)
	}
	return declarations, nil
}

func index[T any](entries map[contract.Ref]declaration[T], ref contract.Ref, entry declaration[T]) error {
	if old, ok := entries[ref]; ok {
		return fmt.Errorf("%s: metadata.id and metadata.version: duplicate %s@%s (also in %s)", entry.path, ref.ID, ref.Version, old.path)
	}
	entries[ref] = entry
	return nil
}

// Capability returns a detached copy of the exact version.
func (c *Catalog) Capability(ref contract.Ref) (contract.Capability, bool) {
	entry, ok := c.capabilities[ref]
	if !ok {
		return contract.Capability{}, false
	}
	return copyCapability(entry.value), true
}

// Provider returns a detached copy of the exact tool binding.
func (c *Catalog) Provider(ref contract.Ref) (contract.Provider, bool) {
	entry, ok := c.providers[ref]
	if !ok {
		return contract.Provider{}, false
	}
	result := entry.value
	result.Spec.Supports = slices.Clone(result.Spec.Supports)
	result.Spec.Operations = slices.Clone(result.Spec.Operations)
	return result, true
}

// Query filters the primary category and searches names, descriptions and tags.
// A capability must match every supplied tag.
type Query struct {
	Category string
	Text     string
	Tags     []string
}

// Search returns detached capability declarations sorted by ID and version.
func (c *Catalog) Search(query Query) []contract.Capability {
	text := strings.ToLower(strings.TrimSpace(query.Text))
	results := make([]contract.Capability, 0)
	for _, entry := range c.capabilities {
		meta := entry.value.Metadata
		if query.Category != "" && query.Category != meta.Category {
			continue
		}
		if !slicesContainAll(meta.Tags, query.Tags) {
			continue
		}
		if text != "" && !strings.Contains(strings.ToLower(meta.Name+" "+meta.Description+" "+strings.Join(meta.Tags, " ")), text) {
			continue
		}
		results = append(results, copyCapability(entry.value))
	}
	slices.SortFunc(results, func(a, b contract.Capability) int {
		if id := strings.Compare(a.Metadata.ID, b.Metadata.ID); id != 0 {
			return id
		}
		return strings.Compare(a.Metadata.Version, b.Metadata.Version)
	})
	return results
}

func slicesContainAll(tags, required []string) bool {
	for _, tag := range required {
		if !slices.Contains(tags, tag) {
			return false
		}
	}
	return true
}

func copyCapability(value contract.Capability) contract.Capability {
	value.Metadata.Tags = slices.Clone(value.Metadata.Tags)
	value.Spec.Inputs = slices.Clone(value.Spec.Inputs)
	value.Spec.Outputs = slices.Clone(value.Spec.Outputs)
	value.Spec.RequiredActions = slices.Clone(value.Spec.RequiredActions)
	value.Spec.Parameters = maps.Clone(value.Spec.Parameters)
	if value.Spec.DefaultProvider != nil {
		ref := *value.Spec.DefaultProvider
		value.Spec.DefaultProvider = &ref
	}
	for name, param := range value.Spec.Parameters {
		if param.Minimum != nil {
			minimum := *param.Minimum
			param.Minimum = &minimum
		}
		if param.Maximum != nil {
			maximum := *param.Maximum
			param.Maximum = &maximum
		}
		param.Default = copyDefault(param.Default)
		value.Spec.Parameters[name] = param
	}
	return value
}

// Defaults may contain nested mutable YAML collections inside objects.
// Preserve scalar types (including large integers) without a JSON round trip.
func copyDefault(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = copyDefault(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = copyDefault(item)
		}
		return out
	default:
		return value
	}
}

// ProvidersFor returns detached tool declarations for an exact capability version,
// in ID and version order. Disabled declarations remain visible for diagnosis.
func (c *Catalog) ProvidersFor(ref contract.Ref) []contract.Provider {
	return c.providerCopies(c.byCapability[ref])
}

// ProvidersImplementing returns detached declarations, including those kept
// for control of an existing operation after new starts are disabled.
func (c *Catalog) ProvidersImplementing(implementation string) []contract.Provider {
	return c.providerCopies(c.byImplementation[implementation])
}

func (c *Catalog) providerCopies(keys []contract.Ref) []contract.Provider {
	var providers []contract.Provider
	for _, key := range keys {
		p, _ := c.Provider(key)
		providers = append(providers, p)
	}
	slices.SortFunc(providers, func(a, b contract.Provider) int {
		if order := strings.Compare(a.Metadata.ID, b.Metadata.ID); order != 0 {
			return order
		}
		return strings.Compare(a.Metadata.Version, b.Metadata.Version)
	})
	return providers
}
