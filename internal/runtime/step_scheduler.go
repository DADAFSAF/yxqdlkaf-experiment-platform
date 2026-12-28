package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// Bound the number of outstanding step workers separately from Executor slots.
// The current deployment has one recorder listener and a shared model ledger.
const maxActiveSteps = 2

type stepResult struct {
	process    contract.ProcessSession
	readyStep  string
	completion persistence.TrafficCompletion
	err        error
}

type activeSteps map[string]planner.ExecutionStep

func (a activeSteps) conflicts(step planner.ExecutionStep, allowance *modelAllowance, resources map[string]string) bool {
	for key := range a {
		if key == step.ID || (resources[step.ID] != "" && resources[step.ID] == resources[key]) ||
			(allowance.reservations[key] != nil && allowance.reservations[step.ID] != nil) {
			return true
		}
	}
	return false
}

// Only this goroutine owns the dependency frontier, scheduling windows and
// model budget. Workers publish results after the step transaction commits.
func (r *TrafficRuntime) scheduleSteps(ctx context.Context, run persistence.AcceptedRun, plan planner.Execution, control *trafficRunControl) (failure error) {
	finished := make(map[string]persistence.TrafficCompletion, len(plan.Steps))
	active := make(activeSteps)
	windows := make(stepWindows)
	allowance := newModelAllowance(plan)
	results := make(chan stepResult, 2*maxActiveSteps)
	observed := make(map[string]bool)
	resources := make(map[string]string, len(plan.Steps))
	control.readyEvents = results
	control.readiness = make(map[string]string)
	for _, s := range plan.Steps {
		policy, err := r.Policies.policyFor(s)
		if err != nil {
			return err
		}
		resources[s.ID] = policy.exclusive
		control.readiness[s.ID] = s.Binding.Readiness
	}
	link, err := r.bindSustained(ctx, plan, control)
	if err != nil {
		return err
	}
	if link.finish != nil {
		defer func() { failure = errors.Join(failure, link.finish()) }()
	}

	defer func() {
		if failure == nil {
			return
		}
		control.gate.Close()
		control.stop(failure)
		// Keep ownership of the Run until every original worker finishes cleanup.
		for len(active) > 0 {
			result := <-results
			if result.readyStep != "" {
				continue
			}
			delete(active, result.completion.StepKey)
			failure = errors.Join(failure, result.err)
		}
	}()
	for len(finished) < len(plan.Steps) {
		for _, step := range plan.Steps {
			if len(active) >= maxActiveSteps {
				break
			}
			if _, done := finished[step.ID]; done || active.conflicts(step, allowance, resources) {
				continue
			}
			decision := decideDependencies(step, finished, observed)
			if decision.waiting {
				continue
			}
			if err := r.reconcileStorage(control, nil); err != nil {
				return err
			}
			cancelled, err := control.decision()
			if err != nil {
				return err
			}
			workerCtx := control.gate.workerContext(ctx, step.ID)
			var reservation *contract.ModelReservation
			var skip string
			switch {
			case cancelled:
				skip = "run_cancelled"
			case errors.Is(context.Cause(ctx), errDependencyLost):
				skip = "dependency_lost"
			case errors.Is(context.Cause(ctx), errTrafficStorageOutage):
				skip = "storage_outage"
			case ctx.Err() != nil:
				return context.Cause(ctx)
			case errors.Is(context.Cause(workerCtx), errDependencyLost):
				skip = "dependency_lost"
			case decision.blockedBy != nil || allowance.missingFirst(step.ID, finished):
				skip = "prerequisite_unavailable"
			default:
				var ok bool
				if reservation, ok = allowance.reserve(step.ID); !ok {
					skip = "model_budget_exhausted"
				} else if err := r.qualifySteps(ctx, run, plan, finished, windows, step.ID, allowance, observed); err != nil {
					return err
				}
			}
			if skip == "" && step.Binding.ScoreFrom != nil {
				policy, err := r.Policies.policyFor(step)
				if err != nil || policy.bindScore == nil {
					return ErrUnsupportedPlan
				}
				source := step.Binding.ScoreFrom.Step
				evidence, ok := scoreEvidence(run.RunID, source, finished[source])
				if !ok {
					skip = "prerequisite_unavailable"
				} else {
					step.Intent, err = policy.bindScore(step.Intent, evidence)
					if err != nil {
						return err
					}
				}
			}
			deadline := windows[step.ID].Deadline
			active[step.ID] = step
			go func() {
				result := stepResult{completion: persistence.TrafficCompletion{RunID: run.RunID, StepKey: step.ID, Skipped: skip != "", FailureCode: skip}}
				if skip == "prerequisite_unavailable" {
					result.completion.BlockedBy = decision.blockedBy
				}
				if skip == "" {
					result.err = r.executeTrafficStep(workerCtx, run, step, decision.inputs, &result, control, reservation, deadline)
				}
				if result.err == nil {
					result.err = r.commitStep(ctx, control, result.completion)
					if result.err == nil && result.process != nil {
						result.process.Retire()
						result.process = nil
					}
				}
				if result.err != nil {
					// Do not let a sibling cross the launch boundary while the owner is
					// awaiting a database response. Business failures are durable results.
					control.gate.Close()
					control.stop(result.err)
				}
				results <- result
			}()
		}
		if len(active) == 0 {
			return errors.New("frozen traffic steps have unresolved dependencies")
		}
		result := <-results
		if result.readyStep != "" {
			observed[result.readyStep] = true
			// Readiness can unblock a queued step even when no worker is free.
			// No model reservation is selected until the normal admission pass.
			if err := r.qualifySteps(ctx, run, plan, finished, windows, "", allowance, observed); err != nil {
				return err
			}
			continue
		}
		c := result.completion
		delete(active, c.StepKey)
		if result.err != nil {
			return result.err
		}
		if errors.Is(context.Cause(ctx), errReadinessUnconfirmed) {
			return context.Cause(ctx)
		}
		allowance.settle(c)
		finished[c.StepKey] = c
		if link.committed != nil {
			link.committed(c)
		}
	}
	return nil
}

func (r *TrafficRuntime) commitStep(ctx context.Context, control *trafficRunControl, c persistence.TrafficCompletion) error {
	if err := r.reconcileStorage(control, nil); err != nil {
		return err
	}
	c.FinishedAt = time.Now()
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := r.Store.CompleteTrafficStep(save, c)
	if errors.Is(err, persistence.ErrExecutionWriteUnknown) {
		err = r.Store.CompleteTrafficStep(save, c)
	}
	return err
}
