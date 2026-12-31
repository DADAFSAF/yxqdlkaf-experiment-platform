package persistence

import (
	"context"
	"database/sql"
	"errors"
)

// ErrFirstStartUnavailable means the database cannot authorize a new local decision.
var ErrFirstStartUnavailable = errors.New("first start is not authorized")

// ClaimFirstStart consumes the DBA's single-use grant. Never recreate it on
// restart, upgrade or restore. An unknown commit outcome requires manual review.
func ClaimFirstStart(ctx context.Context, db *sql.DB, generation string) error {
	var present bool
	if err := db.QueryRowContext(ctx, "SELECT to_regclass(format('%I.platform_first_start',current_schema())) IS NOT NULL").Scan(&present); err != nil {
		return err
	}
	if !present {
		return ErrFirstStartUnavailable
	}
	var claimed bool
	err := db.QueryRowContext(ctx, `DELETE FROM platform_first_start
 WHERE generation=$1 AND NOT EXISTS (SELECT 1 FROM scenario_versions)
 AND NOT EXISTS (SELECT 1 FROM artifacts) AND NOT EXISTS (SELECT 1 FROM retrospectives)
 AND NOT EXISTS (SELECT 1 FROM runs) RETURNING true`, generation).Scan(&claimed)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrFirstStartUnavailable
	}
	return err
}
