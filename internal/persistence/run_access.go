package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// CheckRunAccess checks the live session without creating a probe Run. The
// admission transaction and subsequent step updates need distinct privileges.
// A comma-separated has_table_privilege argument would accept any one grant.
func CheckRunAccess(ctx context.Context, db *sql.DB) error {
	var ok bool
	err := db.QueryRowContext(ctx, `
        SELECT NOT current_setting('transaction_read_only')::boolean
            AND NOT pg_is_in_recovery()
            AND has_schema_privilege(current_schema(), 'USAGE')
            AND has_table_privilege('plans', 'SELECT')
            AND NOT EXISTS (
                SELECT 1 FROM (VALUES
                    ('runs',true), ('requests',false), ('step_runs',true),
                    ('run_events',false), ('attempts',true)
                ) AS required(rel, needs_update)
                WHERE NOT has_table_privilege(rel, 'SELECT')
                   OR NOT has_table_privilege(rel, 'INSERT')
                   OR (needs_update AND NOT has_table_privilege(rel, 'UPDATE'))
            )`).Scan(&ok)
	if err != nil {
		return fmt.Errorf("check run storage access: %w", err)
	}
	if !ok {
		return errors.New("run storage is read-only or missing required grants")
	}
	return nil
}
