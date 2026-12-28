package runtime

import (
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// Only the serial Run owner mutates this projection. The first start intent
// commits the reservation before dispatch. Each step_finished settles one side.
type modelAllowance struct {
	remaining    int64
	reservations map[string]*contract.ModelReservation
	held         map[string]bool
	exhausted    bool
	invalidUsage bool
	optional     map[string]bool
}

func newModelAllowance(plan planner.Execution) *modelAllowance {
	a := &modelAllowance{reservations: make(map[string]*contract.ModelReservation), held: make(map[string]bool)}
	if plan.ModelBudget == nil {
		return a
	}
	a.remaining = plan.ModelBudget.Limit
	a.optional = map[string]bool{}
	for _, step := range plan.Steps {
		if n := step.Limits["model_calls"]; n > 0 {
			a.reservations[step.ID] = &contract.ModelReservation{First: step.ID, PerStep: n}
		}
	}
	for _, pair := range plan.ModelBudget.Pairs {
		reservation := a.reservations[pair.A]
		reservation.Second = pair.B
		a.reservations[pair.B] = reservation
	}
	for _, step := range plan.Steps {
		src := step.Binding.ScoreFrom
		if src == nil {
			continue
		}
		score := a.reservations[step.ID]
		score.Scores = src.Step
		if src.Optional {
			a.optional[step.ID] = true
			continue
		}
		parent := a.reservations[src.Step]
		if parent != nil {
			if parent.First == src.Step {
				parent.FirstScore = step.ID
			} else {
				parent.SecondScore = step.ID
			}
			parent.PerScore = score.PerStep
		}
	}
	return a
}

// If A was skipped for an unmet dependency, B lacks a comparable start.
func (a *modelAllowance) missingFirst(step string, finished map[string]persistence.TrafficCompletion) bool {
	r := a.reservations[step]
	if r == nil || step != r.Second {
		return false
	}
	first := finished[r.First]
	return first.Skipped && first.FailureCode != "model_budget_exhausted"
}

func (a *modelAllowance) reserve(step string) (*contract.ModelReservation, bool) {
	r := a.reservations[step]
	if r == nil {
		return nil, true
	}
	if a.held[step] {
		return r, true
	}
	if a.invalidUsage || a.exhausted && !a.optional[step] || step != r.First || r.Scores != "" && !a.optional[step] {
		return nil, false
	}
	members := [...]string{step, r.Second, r.FirstScore, r.SecondScore}
	left := a.remaining
	for _, id := range members {
		if id == "" {
			continue
		}
		cost := a.reservations[id].PerStep
		if cost > left {
			if !a.optional[step] {
				a.exhausted = true
			}
			return nil, false
		}
		left -= cost
	}
	a.remaining = left
	for _, id := range members {
		if id != "" {
			a.held[id] = true
		}
	}
	return r, true
}

// settle runs only after durable completion, including proof of non-delivery
// for a skipped step. Missing final usage retains the full reservation.
func (a *modelAllowance) settle(c persistence.TrafficCompletion) {
	if !a.held[c.StepKey] {
		return
	}
	delete(a.held, c.StepKey)
	limit := a.reservations[c.StepKey].PerStep
	if c.Remote == nil {
		a.remaining += limit
		return
	}
	facts := c.Remote.Facts
	if facts == nil || facts.ModelCalls == nil {
		return
	}
	used := *facts.ModelCalls
	if used < 0 || used > limit {
		a.invalidUsage = true
		return
	}
	a.remaining += limit - used
}
