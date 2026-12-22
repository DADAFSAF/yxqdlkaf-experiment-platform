package planner

import (
	"fmt"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

// StartCapacity describes the real deployment pool shared by selected bindings.
// Local processes retain a slot until exit. HTTP uses one only during submission.
type StartCapacity struct {
	Pool      string
	Slots     int
	UntilExit bool
}

// CheckStartCapacity checks peak mandatory overlap at each launch. It does not
// reserve slots or treat independent branches as mandatory concurrent work.
func CheckStartCapacity(steps []ExecutionStep, pools map[string]StartCapacity) error {
	limits := map[string]int{}
	known := map[string]bool{}
	outputs := map[string]map[string]Output{}
	g := make(waitGraph)
	overlap := false
	for _, s := range steps {
		pool := pools[s.Binding.ExecutorImplementation.ID]
		if pool.Pool == "" || pool.Slots < 1 {
			return &RelationshipError{s.ID, "executor", "missing execution pool capacity"}
		}
		if n, ok := limits[pool.Pool]; ok && n != pool.Slots {
			return &RelationshipError{s.ID, "executor", "conflicting capacities for " + pool.Pool}
		}
		limits[pool.Pool] = pool.Slots
		known[s.ID] = true
		outputs[s.ID] = s.Outputs
		if err := g.addStages(s.ID, s.Outputs); err != nil {
			return err
		}
		if s.StopAfter != nil {
			overlap = true
		}
		for _, d := range s.Dependencies {
			if d.Gate == scenario.WhileRunning {
				overlap = true
			}
		}
	}
	if !overlap {
		return nil
	}
	for _, s := range steps {
		step := scenario.Step{ID: s.ID, Dependencies: s.Dependencies, Inputs: s.Inputs, StopAfter: s.StopAfter}
		if err := g.addConnections(step, known, outputs); err != nil {
			return err
		}
	}
	reverse := make(waitGraph)
	for k, edges := range g {
		for _, v := range edges {
			reverse.after(v, k)
		}
	}
	for _, s := range steps {
		before := g.reachable(point(s.ID, start))
		after := reverse.reachable(point(s.ID, start))
		uses := map[string][]string{}
		for _, other := range steps {
			pool := pools[other.Binding.ExecutorImplementation.ID]
			// A predecessor is still occupying capacity if its start must
			// precede this launch and its exit must follow it.
			if other.ID == s.ID || pool.UntilExit && before[point(other.ID, start)] && after[point(other.ID, exit)] {
				uses[pool.Pool] = append(uses[pool.Pool], other.ID)
			}
		}
		for _, name := range sortedKeys(uses) {
			ids := uses[name]
			if n := limits[name]; len(ids) > n {
				return &RelationshipError{s.ID, "dependencies", fmt.Sprintf("pool %s requires %d start slots for [%s], available %d, short %d", name, len(ids), strings.Join(ids, ", "), n, len(ids)-n)}
			}
		}
	}
	return nil
}

func (g waitGraph) reachable(root stage) map[stage]bool {
	seen := map[stage]bool{root: true}
	stack := []stage{root}
	for len(stack) > 0 {
		last := len(stack) - 1
		current := stack[last]
		stack = stack[:last]
		for _, next := range g[current] {
			if !seen[next] {
				seen[next] = true
				stack = append(stack, next)
			}
		}
	}
	return seen
}
