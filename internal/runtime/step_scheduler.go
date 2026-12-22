package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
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

func (a activeSteps) conflicts(step planner.ExecutionStep, allowance *modelAllowance) bool {
	for key, other := range a {
		if key == step.ID || (step.Capability.ID == capability.HTTPRecordID && other.Capability.ID == capability.HTTPRecordID) ||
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
	control.readyEvents = results
	control.readiness = make(map[string]string)
	for _, s := range plan.Steps {
		control.readiness[s.ID] = s.Binding.Readiness
		for _, dep := range s.Dependencies {
			if dep.Gate == scenario.WhileRunning {
				if s.Capability == capability.NetworkLatencyRef {
					// The source is bound only once its actual operation and
					// observation stream are known. Process readiness alone
					// cannot authorize a load-dependent intervention.
					if control.latencyStep != "" || len(plan.Steps) != 2 {
						return ErrUnsupportedPlan
					}
					control.latencyStep = s.ID
					continue
				}
				if err := control.gate.bindLive(ctx, dep.Step, s.ID); err != nil {
					return err
				}
				defer control.gate.disposeLive()
				for _, parent := range plan.Steps {
					if parent.ID == dep.Step && parent.Binding.Readiness == contract.CaptureOpenV1 {
						control.overlap = newCaptureOverlap(parent, s)
						finish := control.overlap.watch(control.gate.live.ctx, r.Dispatch, control.gate)
						defer func() { failure = errors.Join(failure, finish()) }()
					}
				}
			}
		}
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
			if _, done := finished[step.ID]; done || active.conflicts(step, allowance) {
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
		control.overlap.committed(c)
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
