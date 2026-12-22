package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// finish is shared with startup recovery. It cannot start a machine task.
// Keep the site check and artifact I/O outside the final Run transaction.
func (s *ResetStage) finish(ctx context.Context, run string, plan planner.Snapshot) error {
	if s == nil || s.Lifecycle == nil || s.Index == nil || s.Handoff == nil || s.Handoff.Runs.DB == nil || s.VerifyReadiness == nil {
		return persistence.ErrResetPending
	}
	runs := s.Handoff.Runs
	target, err := runs.ResetTarget(ctx, run, plan)
	if err != nil {
		return errors.Join(persistence.ErrResetPending, err)
	}
	start := time.Now().UTC().Truncate(time.Microsecond)
	if !start.Before(target.CheckDeadline) {
		return persistence.ErrResetPending
	}
	ctx, cancel := context.WithDeadline(ctx, target.CheckDeadline)
	defer cancel()
	proof, err := s.VerifyReadiness(ctx, target)
	if err != nil {
		return errors.Join(persistence.ErrResetPending, err)
	}
	if proof.Target != target || proof.CheckedAt.Before(start) || proof.CheckedAt.After(time.Now()) || !proof.ValidUntil.After(time.Now()) {
		return persistence.ErrResetPending
	}
	// The verifier may have waited on an external check. Verify that the
	// protected bytes are still readable before lifting the hold.
	reader, err := s.Lifecycle.OpenBound(ctx, s.Index, target.Summary)
	if err != nil {
		return errors.Join(persistence.ErrResetPending, err)
	}
	if err := reader.Close(); err != nil {
		return errors.Join(persistence.ErrResetPending, err)
	}
	err = runs.CompleteResetRun(ctx, proof)
	if errors.Is(err, persistence.ErrExecutionWriteUnknown) {
		save, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		err = runs.CompleteResetRun(save, proof)
	}
	if err != nil {
		return errors.Join(persistence.ErrResetPending, err)
	}
	return nil
}
