package scenario

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
)

// Origin identifies a node in an immutable, flat scenario version.
// Its fields never act as executable references.
type Origin struct {
	Source   Ref    `json:"source"`
	Instance string `json:"instance"`
	Node     string `json:"node"`
}

// StepImport selects all nodes when Include is omitted. External connections
// must name destination keys explicitly, never by accidental key equality.
type StepImport struct {
	Source   Ref          `json:"source"`
	Include  []string     `json:"include,omitempty"`
	External []Connection `json:"external,omitempty"`
}

// Connection maps an omitted predecessor to an existing destination step.
type Connection struct {
	Node string `json:"node"`
	Step string `json:"step"`
}

// ImportSteps expands one saved version without writing a scenario or copying
// project-specific approvals. Save validates the final graph as a single unit.
func (s Service) ImportSteps(ctx context.Context, req StepImport) ([]Step, error) {
	if !req.Source.Valid() {
		return nil, &FieldError{"source", "exact scenario version required"}
	}
	row, err := s.Store.FindVersion(ctx, req.Source)
	if err != nil {
		return nil, err
	}
	d := row.Definition
	if d.Ref != req.Source {
		return nil, &FieldError{"source", "version mismatch"}
	}
	if err := d.ValidateDraft(); err != nil {
		return nil, err
	}
	keys := make(map[string]string, len(d.Steps))
	for i, step := range d.Steps {
		if step.Origin != nil && step.Origin.Source == req.Source {
			return nil, &FieldError{fmt.Sprintf("steps[%d].origin", i), "recursive template source"}
		}
		if req.Include == nil {
			keys[step.ID] = newID()
		} else {
			keys[step.ID] = ""
		}
	}
	if req.Include != nil && len(req.Include) == 0 {
		return nil, &FieldError{"include", "select at least one step"}
	}
	instance := newID()
	for i, k := range req.Include {
		if v, ok := keys[k]; !ok || v != "" {
			return nil, &FieldError{fmt.Sprintf("include[%d]", i), "unknown or duplicate node"}
		}
		keys[k] = newID()
	}

	external := map[string]string{}
	for i, c := range req.External {
		v, ok := keys[c.Node]
		if !ok || v != "" || external[c.Node] != "" || !common.ValidIdentifier(c.Step) {
			return nil, &FieldError{fmt.Sprintf("external[%d]", i), "invalid or ambiguous external connection"}
		}
		external[c.Node] = c.Step
	}
	used := map[string]bool{}
	resolve := func(node string) string {
		if key := keys[node]; key != "" {
			return key
		}
		used[node] = true
		return external[node]
	}
	var steps []Step
	for _, step := range d.Steps {
		if keys[step.ID] == "" {
			continue
		}
		step.Origin = &Origin{Source: req.Source, Instance: instance, Node: step.ID}
		step.ID = keys[step.ID]
		// A store may cache an immutable version shared by concurrent imports.
		step.Parameters = maps.Clone(step.Parameters)
		for name, value := range step.Parameters {
			step.Parameters[name] = slices.Clone(value)
		}
		if mapper := s.MapStepReferences[step.Capability]; mapper != nil {
			if err := mapper(step.Parameters, func(node string, _ Gate) string { return resolve(node) }); err != nil {
				return nil, err
			}
		}
		step.Inputs = maps.Clone(step.Inputs)
		for slot, input := range step.Inputs {
			if input.Artifact == nil {
				input.Step = resolve(input.Step)
			} else {
				file := *input.Artifact
				input.Artifact = &file
			}
			if input.Coverage != nil {
				coverage := *input.Coverage
				coverage.RequiredKeys = slices.Clone(coverage.RequiredKeys)
				input.Coverage = &coverage
			}
			step.Inputs[slot] = input
		}
		step.Dependencies = slices.Clone(step.Dependencies)
		for i, dep := range step.Dependencies {
			step.Dependencies[i].Step = resolve(dep.Step)
		}
		if step.StopAfter != nil {
			stop := *step.StopAfter
			stop.Step = resolve(stop.Step)
			step.StopAfter = &stop
		}
		steps = append(steps, step)
	}
	for k := range used {
		if external[k] == "" {
			return nil, &FieldError{"external", "missing explicit connection for " + k}
		}
	}
	if len(used) != len(external) {
		return nil, &FieldError{"external", "unused connection"}
	}
	if err := rejectRetiredSteps(steps); err != nil {
		return nil, err
	}
	return steps, nil
}

// Only newly imported versions need a source lookup. A copy or revision
// preserves existing provenance and cannot silently relabel the same key.
func (s Service) verifyOrigins(ctx context.Context, d Definition, original []Step) error {
	type nodeKey struct{ instance, node string }
	priorKeys := map[nodeKey]string{}
	prior := map[string]Step{}
	for _, step := range original {
		prior[step.ID] = step
		if o := step.Origin; o != nil {
			priorKeys[nodeKey{o.Instance, o.Node}] = step.ID
		}
	}
	seen := map[nodeKey]bool{}
	sources := map[string]Ref{}
	versions := map[Ref]map[string]Ref{}
	for i, step := range d.Steps {
		o := step.Origin
		field := fmt.Sprintf("steps[%d].origin", i)
		old, known := prior[step.ID]
		if known && ((old.Origin == nil) != (o == nil) || o != nil && (*old.Origin != *o || old.Capability != step.Capability)) {
			return &FieldError{field, "existing step origin cannot change"}
		}
		if o == nil {
			continue
		}
		key := nodeKey{o.Instance, o.Node}
		if oldID, ok := priorKeys[key]; ok && oldID != step.ID {
			return &FieldError{field, "existing template step key cannot change"}
		}
		if !o.Source.Valid() || !common.ValidIdentifier(o.Instance) || !common.ValidIdentifier(o.Node) || seen[key] || o.Source == d.Ref {
			return &FieldError{field, "invalid, recursive or duplicate template node"}
		}
		if src, ok := sources[o.Instance]; ok && src != o.Source {
			return &FieldError{field, "instance must have one source version"}
		}
		seen[key] = true
		sources[o.Instance] = o.Source
		if known {
			continue
		}
		nodes := versions[o.Source]
		if nodes == nil {
			row, err := s.Store.FindVersion(ctx, o.Source)
			if err != nil {
				return err
			}
			if row.Definition.Ref != o.Source {
				return &FieldError{field, "source version mismatch"}
			}
			nodes = map[string]Ref{}
			for _, node := range row.Definition.Steps {
				nodes[node.ID] = node.Capability
			}
			versions[o.Source] = nodes
		}
		if nodes[o.Node] != step.Capability {
			return &FieldError{field, "source node or capability does not match"}
		}
	}
	return nil
}
