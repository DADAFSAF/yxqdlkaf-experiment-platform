package persistence

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/migrations"
)

type migration struct {
	name   string
	digest string
	sql    string
}

// CheckSchema validates the migration ledger and key structures without changing the database.
func CheckSchema(ctx context.Context, db *sql.DB) error {
	scripts, err := applicationMigrations()
	if err != nil {
		return err
	}
	applied, err := appliedMigrations(ctx, db)
	if err != nil {
		return err
	}
	if !slices.EqualFunc(applied, scripts, sameMigration) {
		return errors.New("database migration ledger differs from the running schema")
	}
	return checkStructures(ctx, db, len(scripts))
}

// InitializeSchema explicitly applies the embedded scripts. Invoke it from an
// exclusive maintenance command. Before changing a populated schema,
// prepare must publish a verified backup of this exact database.
func InitializeSchema(ctx context.Context, db *sql.DB, prepare func(context.Context) error) error {
	scripts, err := applicationMigrations()
	if err != nil {
		return err
	}
	applied, err := appliedMigrations(ctx, db)
	if err != nil {
		return err
	}
	if len(applied) > len(scripts) || !slices.EqualFunc(applied, scripts[:len(applied)], sameMigration) {
		return errors.New("database migration ledger is not an unchanged prefix")
	}
	if err := checkStructures(ctx, db, len(applied)); err != nil {
		return err
	}
	if err := checkMigrationSource(ctx, db, len(applied)); err != nil {
		return err
	}
	if len(applied) == len(scripts) {
		return nil
	}
	if err := protectMigrationSource(ctx, db, len(applied), prepare); err != nil {
		return err
	}
	for i, script := range scripts[len(applied):] {
		batch := len(applied) + i + 1
		if err := applyMigration(ctx, db, script, batch); err != nil {
			return err
		}
	}
	return CheckSchema(ctx, db)
}

func checkMigrationSource(ctx context.Context, db *sql.DB, batches int) error {
	if batches > 0 {
		if err := checkScenarioOrigin(ctx, db); err != nil {
			return err
		}
	}
	if batches >= 2 {
		// After batch 002 and before 003, the artifact-use evidence required
		// to prove a Run was released does not exist. An empty table is safe.
		query := "SELECT EXISTS (SELECT 1 FROM runs)"
		if batches >= 3 {
			query = "SELECT EXISTS (SELECT 1 FROM runs r WHERE NOT (" + releasedRunSQL + "))"
		}
		var unresolved bool
		if err := db.QueryRowContext(ctx, query).Scan(&unresolved); err != nil {
			return fmt.Errorf("verify pre-migration Run release: %w", err)
		}
		if unresolved {
			return errors.New("unresolved Runs require reconciliation before database initialization")
		}
	}
	return nil
}

// Every other business record references one of these roots. A partial
// empty initialization can resume without manufacturing a recovery point.
func protectMigrationSource(ctx context.Context, db *sql.DB, batches int, prepare func(context.Context) error) error {
	if batches == 0 {
		return nil
	}
	roots := "SELECT 1 FROM scenario_versions"
	if batches >= 3 {
		roots += " UNION ALL SELECT 1 FROM artifacts"
	}
	if batches >= 4 {
		roots += " UNION ALL SELECT 1 FROM retrospectives"
	}
	var populated bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS ("+roots+")").Scan(&populated); err != nil {
		return fmt.Errorf("inspect migration source: %w", err)
	}
	if !populated {
		return nil
	}
	if batches < 4 || prepare == nil {
		return errors.New("populated migration source requires a supported recovery point")
	}
	if err := prepare(ctx); err != nil {
		return fmt.Errorf("pre-migration backup: %w", err)
	}
	return ctx.Err()
}

func sameMigration(a, b migration) bool { return a.name == b.name && a.digest == b.digest }

func applicationMigrations() ([]migration, error) {
	files, err := fs.Glob(migrations.Scripts, "*.sql")
	if err != nil {
		return nil, err
	}
	scripts := make([]migration, 0, len(files))
	for i, file := range files {
		if !strings.HasPrefix(file, fmt.Sprintf("%03d_", i+1)) {
			return nil, errors.New("embedded migration sequence has a gap")
		}
		raw, err := migrations.Scripts.ReadFile(file)
		if err != nil {
			return nil, err
		}
		normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
		hash := sha256.Sum256([]byte(normalized))
		body, opened := strings.CutPrefix(strings.TrimSpace(normalized), "BEGIN;")
		body, closed := strings.CutSuffix(body, "COMMIT;")
		if !opened || !closed {
			return nil, fmt.Errorf("migration %s lacks its explicit transaction wrapper", file)
		}
		scripts = append(scripts, migration{name: file, digest: hex.EncodeToString(hash[:]), sql: body})
	}
	if len(scripts) == 0 {
		return nil, errors.New("no embedded database migrations")
	}
	return scripts, nil
}

func appliedMigrations(ctx context.Context, db *sql.DB) ([]migration, error) {
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT to_regclass('platform_schema_migrations') IS NOT NULL").Scan(&exists); err != nil {
		return nil, fmt.Errorf("inspect migration ledger: %w", err)
	}
	if !exists {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, "SELECT version, filename, sha256 FROM platform_schema_migrations ORDER BY version")
	if err != nil {
		return nil, fmt.Errorf("read migration ledger: %w", err)
	}
	defer rows.Close()
	var applied []migration
	for rows.Next() {
		var version int
		var entry migration
		if err := rows.Scan(&version, &entry.name, &entry.digest); err != nil {
			return nil, fmt.Errorf("decode previously applied migration: %w", err)
		}
		if version != len(applied)+1 {
			return nil, errors.New("migration ledger has a gap")
		}
		applied = append(applied, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	return applied, nil
}

func applyMigration(ctx context.Context, db *sql.DB, script migration, batch int) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration %s: %w", script.name, err)
	}
	defer tx.Rollback()
	if batch == 1 {
		_, err = tx.ExecContext(ctx, `
			CREATE TABLE platform_schema_migrations (
				version integer PRIMARY KEY, filename text NOT NULL, sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
				applied_at timestamptz NOT NULL DEFAULT statement_timestamp()
			)`)
		if err != nil {
			return fmt.Errorf("create migration ledger: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, script.sql); err != nil {
		return fmt.Errorf("apply migration %s: %w", script.name, err)
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO platform_schema_migrations (version,filename,sha256) VALUES ($1,$2,$3)",
		batch, script.name, script.digest)
	if err != nil {
		return fmt.Errorf("record migration %s: %w", script.name, err)
	}
	if err := tx.Commit(); err != nil {
		// Caller must check the committed ledger and schema on a new attempt.
		return fmt.Errorf("migration %s commit outcome unknown: %w", script.name, err)
	}
	return nil
}

func checkStructures(ctx context.Context, db *sql.DB, batches int) error {
	required := []map[string][]string{
		{"scenario_versions": {"project_id", "definition", "base_version"}, "plans": {"snapshot", "digest", "submission_generation"}},
		{"runs": {"slot_released_at", "run_deadline_at", "outcome_event_seq"}, "requests": {"idem_key", "request_digest"},
			"step_runs": {"ordinal", "status", "schedulable_at", "step_deadline_at", "ready_at"}, "attempts": {"intent", "intent_digest", "external_handle"},
			"run_events": {"seq", "internal_request_id", "result_id"}, "resource_leases": {"release_state", "released_at"},
			"run_recovery_cases": {"fact_key", "closed_at"}},
		{"artifacts": {"body_key", "producer_attempt", "availability", "expires_at", "source_ref"}, "artifact_uses": {"attempt_id", "released_at"},
			"dataset_versions": {"manifest_artifact_id"}, "evidence": {"operation_id", "source_ref"}},
	}
	required = append(required, map[string][]string{
		"evaluations": {"initial", "state", "fixed_inputs"}, "reports": {"evaluation_id", "version"},
		"baselines": {"compare_contract"}, "retrospectives": {"source_ref"}, "retrospective_reports": {"report_version"},
	})
	required = append(required, nil, map[string][]string{"artifacts": {"upload_project_id"}})
	for i, tables := range required {
		if i >= batches {
			break
		}
		for table, columns := range tables {
			for _, column := range columns {
				var exists bool
				err := db.QueryRowContext(ctx, `
					SELECT EXISTS (SELECT 1 FROM pg_attribute
						WHERE attrelid=to_regclass($1) AND attname=$2 AND attnum>0 AND NOT attisdropped)`, table, column).Scan(&exists)
				if err != nil {
					return fmt.Errorf("verify schema structure: %w", err)
				}
				if !exists {
					return fmt.Errorf("required database column missing (%s.%s)", table, column)
				}
			}
		}
	}
	if batches >= 5 {
		var valid bool
		err := db.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM pg_constraint c
				JOIN pg_index i ON i.indexrelid=c.conindid
				JOIN pg_attribute r ON r.attrelid=c.conrelid AND r.attname='run_id'
				JOIN pg_attribute v ON v.attrelid=c.conrelid AND v.attname='version'
				WHERE c.conrelid=to_regclass('reports') AND c.contype='u'
				AND c.conkey=ARRAY[r.attnum,v.attnum] AND i.indisvalid AND i.indisunique
			)`).Scan(&valid)
		if err != nil {
			return fmt.Errorf("verify report version constraint: %w", err)
		}
		if !valid {
			return errors.New("required unique report version per run missing")
		}
	}
	return nil
}
