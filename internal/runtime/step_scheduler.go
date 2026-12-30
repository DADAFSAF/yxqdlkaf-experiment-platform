package runtime

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// Bound the number of outstanding step workers separately from Executor slots.
// The current deployment has one recorder listener and a shared model ledger.
func (r *TrafficRuntime) stepLimit() int {
	if r.MaxActiveSteps != nil && *r.MaxActiveSteps >= 2 && *r.MaxActiveSteps <= 8 {
		return int(*r.MaxActiveSteps)
	}
	return 2
}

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
	maxActiveSteps := r.stepLimit()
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
	// Only a committed result or readiness event changes the dependency
	// frontier. One scan opens all ordinary windows for that frontier.
	front := stepFrontier{run: run, plan: plan, control: control, finished: finished, windows: windows, allowance: allowance, observed: observed, active: active, results: results}
	return r.advanceSteps(ctx, &front, resources, link)
}

type stepFrontier struct {
	run       persistence.AcceptedRun
	plan      planner.Execution
	control   *trafficRunControl
	finished  map[string]persistence.TrafficCompletion
	windows   stepWindows
	allowance *modelAllowance
	observed  map[string]bool
	active    activeSteps
	results   chan stepResult
	qualified bool
}

func (r *TrafficRuntime) advanceSteps(ctx context.Context, f *stepFrontier, resources map[string]string, link sustainedLink) error {
	plan, finished, active, allowance, observed := f.plan, f.finished, f.active, f.allowance, f.observed
	maxActiveSteps := r.stepLimit()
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
			if err := r.scheduleOne(ctx, f, step, decision); err != nil {
				return err
			}
		}
		if err := r.receiveStep(ctx, f, link); err != nil {
			return err
		}
	}
	return nil
}

func (r *TrafficRuntime) receiveStep(ctx context.Context, f *stepFrontier, link sustainedLink) error {
	active, results, observed, finished, allowance := f.active, f.results, f.observed, f.finished, f.allowance
	run, plan, windows := f.run, f.plan, f.windows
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
		f.qualified = true
		return nil
	}
	f.qualified = false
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
	return nil
}

func (r *TrafficRuntime) scheduleOne(ctx context.Context, f *stepFrontier, step planner.ExecutionStep, decision dependencyDecision) error {
	control, run, finished, allowance := f.control, f.run, f.finished, f.allowance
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
		reservation, skip, err = r.reserveStep(ctx, f, step)
		if err != nil {
			return err
		}
	}
	if skip == "" && step.Binding.ScoreFrom != nil {
		skip, err = r.bindStepScore(f, &step)
		if err != nil {
			return err
		}
	}
	window := f.windows[step.ID]
	f.active[step.ID] = step
	x := stepExecution{run: run, step: step, inputs: decision.inputs, control: control, reservation: reservation, deadline: window.Deadline}
	go r.runWorker(ctx, workerCtx, x, decision, skip, window.Eligible)
	return nil
}

func (r *TrafficRuntime) reserveStep(ctx context.Context, f *stepFrontier, step planner.ExecutionStep) (*contract.ModelReservation, string, error) {
	reservation, ok := f.allowance.reserve(step.ID)
	if !ok {
		return nil, "model_budget_exhausted", nil
	}
	if !f.qualified || f.allowance.reservations[step.ID] != nil {
		if err := r.qualifySteps(ctx, f.run, f.plan, f.finished, f.windows, step.ID, f.allowance, f.observed); err != nil {
			return nil, "", err
		}
		f.qualified = true
	}
	return reservation, "", nil
}

func (r *TrafficRuntime) bindStepScore(f *stepFrontier, step *planner.ExecutionStep) (string, error) {
	policy, err := r.Policies.policyFor(*step)
	if err != nil || policy.bindScore == nil {
		return "", ErrUnsupportedPlan
	}
	source := step.Binding.ScoreFrom.Step
	evidence, ok := scoreEvidence(f.run.RunID, source, f.finished[source])
	if !ok {
		return "prerequisite_unavailable", nil
	}
	step.Intent, err = policy.bindScore(step.Intent, evidence)
	return "", err
}

func (r *TrafficRuntime) runWorker(ctx, workerCtx context.Context, x stepExecution, decision dependencyDecision, skip string, eligible time.Time) {
	run, step, control := x.run, x.step, x.control
	started := time.Now()
	result := stepResult{completion: persistence.TrafficCompletion{RunID: run.RunID, StepKey: step.ID, Skipped: skip != "", FailureCode: skip}}
	if skip == "prerequisite_unavailable" {
		result.completion.BlockedBy = decision.blockedBy
	}
	if skip == "" {
		x.worker = &result
		result.err = r.executeTrafficStep(workerCtx, x)
		if !eligible.IsZero() {
			slog.Info("step timing", "run_id", run.RunID, "step", step.ID, "scheduler_wait_ms", max(0, started.Sub(eligible).Milliseconds()), "worker_ms", time.Since(started).Milliseconds())
		}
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
	control.readyEvents <- result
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
