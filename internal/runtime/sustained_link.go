package runtime

import (
	"context"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type sustainedLink struct {
	committed func(persistence.TrafficCompletion)
	finish    func() error
}

func (r *TrafficRuntime) bindSustained(ctx context.Context, plan planner.Execution, control *trafficRunControl) (sustainedLink, error) {
	pair, err := r.Policies.sustainedPair(plan.Steps)
	if err != nil || pair == nil {
		return sustainedLink{}, err
	}
	return pair.policy.sustain(ctx, r.Dispatch, control, *pair.source, *pair.child)
}

type sustainedPair struct {
	source, child *planner.ExecutionStep
	policy        stepPolicy
}

// Validate the whole pair before opening a watcher. The source policy
// decides whether serial steps can accompany this single overlap.
func (t StepPolicies) sustainedPair(steps []planner.ExecutionStep) (*sustainedPair, error) {
	var source, child *planner.ExecutionStep
	for i := range steps {
		step := &steps[i]
		for _, dep := range step.Dependencies {
			if dep.Gate != scenario.WhileRunning {
				continue
			}
			if child != nil || dep.Step == step.ID || dep.Step == "" {
				return nil, ErrUnsupportedPlan
			}
			child = step
			for j := range steps {
				if steps[j].ID == dep.Step {
					source = &steps[j]
					break
				}
			}
			if source == nil {
				return nil, ErrUnsupportedPlan
			}
		}
	}
	if child == nil {
		return nil, nil
	}
	src, err := t.policyFor(*source)
	if err != nil || src.sustain == nil {
		return nil, ErrUnsupportedPlan
	}
	dst, err := t.policyFor(*child)
	if err != nil || dst.requiredSource != (contract.Ref{}) && dst.requiredSource != source.AdapterContract {
		return nil, ErrUnsupportedPlan
	}
	if src.validateLink == nil || !src.validateLink(steps, *source, *child) {
		return nil, ErrUnsupportedPlan
	}
	return &sustainedPair{source, child, src}, nil
}
