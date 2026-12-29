// Package planner validates expanded scenario relationships before freezing a plan.
package planner

import (
	"fmt"
	"slices"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// Availability identifies when a selected binding can deliver a named output.
type Availability string

const (
	// DuringOperation requires a ready operation.
	DuringOperation Availability = "while_running"
	// AfterExit requires confirmation that the operation ended.
	AfterExit Availability = "after_exit"
)

// Output describes a named output from the selected binding.
type Output struct {
	Availability       Availability
	RequiredForSuccess bool
	RequiredForCleanup bool
}

// RelationshipError identifies a bad dependency or a wait cycle in the scenario.
type RelationshipError struct {
	Step   string
	Field  string
	Detail string
}

func (e *RelationshipError) Error() string {
	return fmt.Sprintf("step %q %s: %s", e.Step, e.Field, e.Detail)
}

type stage struct {
	step   string
	phase  string
	output string
}

func (s stage) String() string {
	if s.output != "" {
		return s.step + ".output[" + s.output + "]"
	}
	return s.step + "." + s.phase
}

const (
	start    = "start"
	ready    = "ready"
	stop     = "request_stop"
	exit     = "exit"
	success  = "success"
	terminal = "terminal"
)

func point(step, phase string) stage { return stage{step: step, phase: phase} }
func slot(step, name string) stage   { return stage{step: step, output: name} }

type waitGraph map[stage][]stage

func (g waitGraph) after(dependent, prerequisite stage) {
	g[dependent] = append(g[dependent], prerequisite)
}

// ValidateRelationships checks the expanded steps using output contracts of
// the already selected bindings, indexed by step key. Every step needs a binding.
func ValidateRelationships(steps []scenario.Step, outputs map[string]map[string]Output) error {
	known := make(map[string]bool, len(steps))
	graph := make(waitGraph)
	for _, step := range steps {
		if strings.TrimSpace(step.ID) == "" || known[step.ID] {
			return &RelationshipError{step.ID, "id", "missing or repeated step key"}
		}
		known[step.ID] = true
		binding, ok := outputs[step.ID]
		if !ok {
			return &RelationshipError{step.ID, "provider", "missing selected output contract"}
		}
		if err := graph.addStages(step.ID, binding); err != nil {
			return err
		}
	}
	for _, step := range steps {
		if err := graph.addConnections(step, known, outputs); err != nil {
			return err
		}
	}
	return graph.checkCycles()
}

func (g waitGraph) addStages(step string, outputs map[string]Output) error {
	g.after(point(step, ready), point(step, start))
	g.after(point(step, exit), point(step, start))
	g.after(point(step, success), point(step, exit))
	g.after(point(step, terminal), point(step, exit))
	for _, name := range sortedKeys(outputs) {
		output := outputs[name]
		switch output.Availability {
		case DuringOperation:
			g.after(slot(step, name), point(step, ready))
		case AfterExit:
			g.after(slot(step, name), point(step, exit))
		default:
			return &RelationshipError{step, "outputs." + name, "unknown availability phase"}
		}
		if output.RequiredForSuccess {
			g.after(point(step, success), slot(step, name))
		}
		if output.RequiredForCleanup {
			g.after(point(step, terminal), slot(step, name))
		}
	}
	return nil
}

// ValidateInputCoverage applies the same partial consumption rules to drafts and frozen inputs.
func ValidateInputCoverage(step, name string, input scenario.Source, deps []scenario.Dependency) error {
	if input.Coverage == nil {
		return nil
	}
	field := "inputs." + name
	if input.Artifact != nil || input.Step == "" || input.Output == "" || !input.Coverage.Valid() {
		return &RelationshipError{step, field, "partial coverage requires a named output and a valid range"}
	}
	if !slices.Contains(deps, scenario.Dependency{Step: input.Step, Gate: scenario.AfterTerminal}) {
		return &RelationshipError{step, field, "partial coverage requires an after_terminal dependency"}
	}
	return nil
}

func (g waitGraph) addConnections(step scenario.Step, known map[string]bool, outputs map[string]map[string]Output) error {
	for i, dep := range step.Dependencies {
		predecessor, err := dependencyStage(dep, step.ID, fmt.Sprintf("dependencies[%d]", i), known)
		if err != nil {
			return err
		}
		g.after(point(step.ID, start), predecessor)
		if dep.Gate == scenario.WhileRunning {
			// In the normal path the predecessor must survive the dependent operation.
			g.after(point(dep.Step, exit), point(step.ID, exit))
		}
	}
	for _, name := range sortedKeys(step.Inputs) {
		input := step.Inputs[name]
		field := "inputs." + name
		if err := ValidateInputCoverage(step.ID, name, input, step.Dependencies); err != nil {
			return err
		}
		if input.Artifact != nil {
			if !input.Artifact.Valid() || input.Step != "" || input.Output != "" {
				return &RelationshipError{step.ID, field, "expected one artifact version or one step output"}
			}
			continue
		}
		if _, ok := outputs[input.Step][input.Output]; !known[input.Step] || !ok {
			return &RelationshipError{step.ID, field, "unknown producer or named output"}
		}
		g.after(point(step.ID, start), slot(input.Step, input.Output))
	}
	if step.StopAfter == nil {
		return nil
	}
	if step.StopAfter.Gate == scenario.WhileRunning {
		return &RelationshipError{step.ID, "stop_after", "normal stop requires a discrete phase"}
	}
	predecessor, err := dependencyStage(*step.StopAfter, step.ID, "stop_after", known)
	if err != nil {
		return err
	}
	g.after(point(step.ID, stop), point(step.ID, start))
	g.after(point(step.ID, stop), predecessor)
	g.after(point(step.ID, exit), point(step.ID, stop))
	return nil
}

func dependencyStage(dep scenario.Dependency, step, field string, known map[string]bool) (stage, error) {
	if dep.Step == step || !known[dep.Step] {
		return stage{}, &RelationshipError{step, field, "unknown or self-referential predecessor " + dep.Step}
	}
	switch dep.Gate {
	case scenario.AfterSuccess:
		return point(dep.Step, success), nil
	case scenario.AfterTerminal:
		return point(dep.Step, terminal), nil
	case scenario.WhenReady, scenario.WhileRunning:
		return point(dep.Step, ready), nil
	default:
		return stage{}, &RelationshipError{step, field, "unknown condition " + string(dep.Gate)}
	}
}

func (g waitGraph) checkCycles() error {
	visited := make(map[stage]bool)
	active := make(map[stage]int)
	var path []stage
	var visit func(stage) error
	visit = func(node stage) error {
		if index, ok := active[node]; ok {
			cycle := make([]string, 0, len(path)-index+1)
			for _, item := range path[index:] {
				cycle = append(cycle, item.String())
			}
			cycle = append(cycle, node.String())
			return &RelationshipError{node.step, "relationships", "wait cycle " + strings.Join(cycle, " -> ")}
		}
		if visited[node] {
			return nil
		}
		active[node] = len(path)
		path = append(path, node)
		for _, prerequisite := range g[node] {
			if err := visit(prerequisite); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		delete(active, node)
		visited[node] = true
		return nil
	}

	nodes := make([]stage, 0, len(g))
	for node := range g {
		nodes = append(nodes, node)
	}
	slices.SortFunc(nodes, func(a, b stage) int {
		return strings.Compare(a.String(), b.String())
	})
	for _, node := range nodes {
		if err := visit(node); err != nil {
			return err
		}
	}
	return nil
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
