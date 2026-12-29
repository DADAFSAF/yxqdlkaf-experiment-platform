package runtime

import (
	"maps"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type dependencyDecision struct {
	inputs    map[string]contract.Ref
	waiting   bool
	blockedBy *persistence.StepBasis
	basis     []persistence.StepBasis
}

func terminalBasis(key, condition string, c persistence.TrafficCompletion) persistence.StepBasis {
	status := "succeeded"
	if c.Skipped {
		status = "skipped"
	} else if c.FailureCode != "" {
		status = "failed"
	}
	return persistence.StepBasis{Step: key, Condition: condition, Status: status, AttemptID: c.AttemptID, FailureCode: c.FailureCode}
}

// Examine every unresolved edge until a definitive blocker is found. Map
// iteration cannot decide which invalid input is reported to the operator.
func decideDependencies(step planner.ExecutionStep, finished map[string]persistence.TrafficCompletion, observed map[string]bool) dependencyDecision {
	d := dependencyDecision{inputs: make(map[string]contract.Ref, len(step.Inputs))}
	for _, dep := range step.Dependencies {
		_, ended := finished[dep.Step]
		if (dep.Gate == scenario.WhenReady || dep.Gate == scenario.WhileRunning && !ended) && observed[dep.Step] {
			d.basis = append(d.basis, persistence.StepBasis{Step: dep.Step, Condition: string(dep.Gate), Status: "ready"})
			continue
		}
		prev, done := finished[dep.Step]
		if !done {
			d.waiting = true
			continue
		}
		b := terminalBasis(dep.Step, string(dep.Gate), prev)
		if dep.Gate != scenario.AfterTerminal && (dep.Gate != scenario.AfterSuccess || b.Status != "succeeded") {
			return dependencyDecision{blockedBy: &b}
		}
		d.basis = append(d.basis, b)
	}
	for _, slot := range slices.Sorted(maps.Keys(step.Inputs)) {
		source := step.Inputs[slot]
		if source.Artifact != nil {
			d.inputs[slot] = *source.Artifact
			continue
		}
		prev, done := finished[source.Step]
		if !done {
			d.waiting = true
			continue
		}
		b := terminalBasis(source.Step, "output", prev)
		b.Input, b.Output = slot, source.Output
		if prev.Slot != source.Output || !prev.Output.Valid() {
			return dependencyDecision{blockedBy: &b}
		}
		allowed := b.Status == "succeeded"
		if source.Coverage != nil {
			if (!allowed && (prev.Skipped || prev.FailureCode != "generated_partial")) ||
				!slices.Contains(step.Dependencies, scenario.Dependency{Step: source.Step, Gate: scenario.AfterTerminal}) {
				return dependencyDecision{blockedBy: &b}
			}
			allowed, b.Shortfall = source.Coverage.CheckCoverage(prev.Coverage)
			if allowed {
				b.Coverage = prev.Coverage
			}
		}
		if !allowed {
			return dependencyDecision{blockedBy: &b}
		}
		b.File = &prev.Output
		d.basis = append(d.basis, b)
		d.inputs[slot] = prev.Output
	}
	return d
}
