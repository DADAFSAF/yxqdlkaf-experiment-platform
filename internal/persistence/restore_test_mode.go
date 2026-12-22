package persistence

import (
	"context"
	"database/sql"
	"errors"
)

const restoreTestAuthor = "restore_scenario_test"

// CheckDeployment rejects promotion or backup of a copy used for scenario
// verification. The marker is inserted atomically with the first test version.
func CheckDeployment(ctx context.Context, db *sql.DB) error {
	if err := CheckSchema(ctx, db); err != nil {
		return err
	}
	return checkScenarioOrigin(ctx, db)
}

func checkScenarioOrigin(ctx context.Context, db *sql.DB) error {
	var used bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scenario_versions WHERE created_by=$1)`, restoreTestAuthor).Scan(&used); err != nil {
		return err
	}
	if used {
		return errors.New("scenario verification database cannot be promoted")
	}
	return nil
}

// CheckScenarioTestRole requires a separately named database and an append-only
// scenario writer. Refuse an owner, a read-only connection or a role with
// write access to other application tables before exposing a healthy probe.
func CheckScenarioTestRole(ctx context.Context, db *sql.DB, source string) error {
	var ok bool
	err := db.QueryRowContext(ctx, `
 SELECT current_database() <> $1
    AND NOT current_setting('transaction_read_only')::boolean
    AND has_table_privilege('scenario_versions','INSERT')
    AND NOT EXISTS (
      SELECT 1 FROM pg_class c
      WHERE c.relnamespace = (SELECT relnamespace FROM pg_class WHERE oid='scenario_versions'::regclass)
      AND c.relkind IN ('r','p')
      AND (has_table_privilege(c.oid, 'DELETE,TRUNCATE')
       OR has_any_column_privilege(c.oid, 'UPDATE')
       OR (c.oid <> 'scenario_versions'::regclass AND has_any_column_privilege(c.oid, 'INSERT')))
    )`, source).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("scenario verification requires an isolated database and scenario insert-only role")
	}
	return nil
}
