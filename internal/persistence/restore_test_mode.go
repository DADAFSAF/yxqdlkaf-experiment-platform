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

// ErrVerificationCopy blocks promotion of a database used to test scenario writes.
var ErrVerificationCopy = errors.New("scenario verification database cannot be promoted")

func checkScenarioOrigin(ctx context.Context, db *sql.DB) error {
	var used bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scenario_versions WHERE created_by=$1)`, restoreTestAuthor).Scan(&used); err != nil {
		return err
	}
	if used {
		return ErrVerificationCopy
	}
	return nil
}

// RestoreAccess binds a verification process to an independent database
// and the application schema recorded in the point. Never retain the file
// index in a long-lived readiness handler.
type RestoreAccess struct {
	SourceDatabase string
	Schema         string
	ScenarioTest   bool
}

const restoredIdentity = `current_database()::text <> $1
    AND current_schema()::text = $2
    AND (SELECT relnamespace FROM pg_class WHERE oid='artifacts'::regclass)=current_schema()::regnamespace`

// Check verifies effective grants, including inherited and per-column writes.
// Setting default_transaction_read_only alone does not remove write privileges.
func (a RestoreAccess) Check(ctx context.Context, db *sql.DB) error {
	var ok bool
	err := db.QueryRowContext(ctx, `
 SELECT `+restoredIdentity+`
    AND current_setting('transaction_read_only')::boolean = (NOT $3::boolean)
    AND (SELECT relnamespace FROM pg_class WHERE oid='scenario_versions'::regclass)=current_schema()::regnamespace
    AND has_table_privilege('scenario_versions','INSERT') = $3
    AND NOT EXISTS (
      SELECT 1 FROM pg_class c
      WHERE c.relnamespace = current_schema()::regnamespace
      AND c.relkind IN ('r','p')
      AND (pg_has_role(c.relowner,'USAGE')
       OR NOT has_table_privilege(c.oid, 'SELECT')
       OR has_table_privilege(c.oid, 'DELETE,TRUNCATE,TRIGGER')
       OR has_any_column_privilege(c.oid, 'UPDATE')
       OR ((NOT $3 OR c.oid <> 'scenario_versions'::regclass) AND has_any_column_privilege(c.oid, 'INSERT')))
    )`, a.SourceDatabase, a.Schema, a.ScenarioTest).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("restore requires a separate database, original schema and restricted verification role")
	}
	return nil
}
