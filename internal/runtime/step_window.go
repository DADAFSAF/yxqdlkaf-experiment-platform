package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

type stepWindows map[string]persistence.StepWindow

// The serial owner must start the clocks of independent ready siblings before
// waiting on the first tool. Model steps also need their budget reservation.
func (r *TrafficRuntime) qualifySteps(ctx context.Context, run persistence.AcceptedRun, plan planner.Execution, finished map[string]persistence.TrafficCompletion, windows stepWindows, selected string, allowance *modelAllowance, observed map[string]bool) error {
	now := time.Now().UTC().Truncate(time.Microsecond)
	if !now.Before(run.Deadline) || ctx.Err() != nil {
		return nil
	}
	for _, step := range plan.Steps {
		if _, done := finished[step.ID]; done {
			continue
		}
		if _, fixed := windows[step.ID]; fixed {
			continue
		}
		if step.ID != selected && allowance.reservations[step.ID] != nil {
			continue
		}
		decision := decideDependencies(step, finished, observed)
		if decision.waiting || decision.blockedBy != nil {
			continue
		}
		// Only this Run's committed producer can supply a dynamic input.
		// The ledger independently resolves its evidence before storing the window.
		for _, b := range decision.basis {
			if b.Condition != "output" {
				continue
			}
			producer := finished[b.Step]
			if producer.RunID != run.RunID || producer.StepKey != b.Step || producer.AttemptID == "" || producer.AttemptID != b.AttemptID {
				return persistence.ErrReceiptConflict
			}
		}
		end := minTime(run.Deadline, now.Add(time.Duration(step.BudgetMS)*time.Millisecond)).Truncate(time.Microsecond)
		if !end.After(now) {
			continue
		}
		w := persistence.StepWindow{Eligible: now, Deadline: end, Prerequisites: decision.basis}
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err := r.Store.RecordStepWindow(save, run.RunID, step.ID, w)
		if errors.Is(err, persistence.ErrExecutionWriteUnknown) {
			err = r.Store.RecordStepWindow(save, run.RunID, step.ID, w)
		}
		cancel()
		if err != nil {
			return err
		}
		windows[step.ID] = w
		if ctx.Err() != nil {
			break
		}
	}
	return nil
}
