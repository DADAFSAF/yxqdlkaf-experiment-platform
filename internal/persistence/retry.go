package persistence

import (
	"context"
	"database/sql"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

var (
	ErrRetrySourceNotFound = errors.New("retry source run not found")
	ErrRetryBlocked        = errors.New("failed run not confirmed released")
	ErrRetryMismatch       = errors.New("retry source or execution changed")
)

// RetryMismatch identifies the incompatible reference without exposing frozen values.
type RetryMismatch struct{ Field string }

func (e *RetryMismatch) Error() string { return ErrRetryMismatch.Error() + ": " + e.Field }
func (e *RetryMismatch) Unwrap() error { return ErrRetryMismatch }

func retryLookupError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRetrySourceNotFound
	}
	return err
}

// RetrySource obtains the immutable source after checking the original release facts.
func (r Runs) RetrySource(ctx context.Context, run, plan string) (planner.Snapshot, error) {
	return retrySource(ctx, r.DB, run, plan)
}

func retrySource(ctx context.Context, q queryRower, run, expected string) (planner.Snapshot, error) {
	var id string
	var ready bool
	err := q.QueryRowContext(ctx, `SELECT r.plan_id, r.status='failed' AND `+releasedRunSQL+`
 FROM runs r WHERE r.run_id=$1`, run).Scan(&id, &ready)
	if err != nil {
		return planner.Snapshot{}, retryLookupError(err)
	}
	if expected != "" && expected != id {
		return planner.Snapshot{}, &RetryMismatch{Field: "source_plan_id"}
	}
	if !ready {
		return planner.Snapshot{}, ErrRetryBlocked
	}
	return findPlan(ctx, q, id)
}

// MatchRetry permits a refreshed generation without changing version or execution.
func MatchRetry(source, candidate planner.Snapshot) error {
	switch {
	case source.Scenario.ID != candidate.Scenario.ID:
		return &RetryMismatch{Field: "scenario_id"}
	case source.Scenario.Version != candidate.Scenario.Version:
		return &RetryMismatch{Field: "scenario_version"}
	case source.Digest != candidate.Digest:
		return &RetryMismatch{Field: "plan_digest"}
	}
	return nil
}
