// Package persistence implements PostgreSQL storage contracts for V3.
package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// Plans stores immutable planner snapshots. Initialize DB with an open PostgreSQL pool.
type Plans struct {
	DB *sql.DB
}

var _ planner.PlanStore = Plans{}

// Create commits a plan insert. Failures before Commit are definitive since
// the insert runs in an explicit transaction and no commit has been requested.
func (p Plans) Create(ctx context.Context, snapshot planner.Snapshot) error {
	execution, err := json.Marshal(snapshot.Execution)
	if err != nil {
		return fmt.Errorf("encode frozen execution: %w", err)
	}
	tx, err := p.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin plan transaction: %w", err)
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO plans (
			plan_id, scenario_id, scenario_version, project_id, snapshot,
			digest, submission_generation, created_at
		) VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7, $8)`,
		snapshot.ID, snapshot.Scenario.ID, snapshot.Scenario.Version, snapshot.Execution.ProjectID,
		string(execution), snapshot.Digest, snapshot.Generation, snapshot.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert frozen plan: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit frozen plan: %w: %w", planner.ErrCommitUnknown, err)
	}
	return nil
}

// Find returns a committed plan and checks that its execution still matches the
// persisted execution digest. A missing row returns sql.ErrNoRows.
func (p Plans) Find(ctx context.Context, id string) (planner.Snapshot, error) {
	return findPlan(ctx, p.DB, id)
}

// FrozenPlan loads the original plan of an accepted run and verifies its digest.
func (r Runs) FrozenPlan(ctx context.Context, run string) (planner.Snapshot, error) {
	var id string
	if err := r.DB.QueryRowContext(ctx, "SELECT plan_id FROM runs WHERE run_id=$1", run).Scan(&id); err != nil {
		return planner.Snapshot{}, fmt.Errorf("read run plan: %w", err)
	}
	return findPlan(ctx, r.DB, id)
}

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func findPlan(ctx context.Context, db queryRower, id string) (planner.Snapshot, error) {
	var result planner.Snapshot
	var projectID string
	var execution []byte
	err := db.QueryRowContext(ctx, `
		SELECT plan_id, scenario_id, scenario_version, project_id, snapshot,
			digest, submission_generation, created_at
		FROM plans WHERE plan_id = $1`, id).Scan(&result.ID, &result.Scenario.ID, &result.Scenario.Version,
		&projectID, &execution, &result.Digest, &result.Generation, &result.CreatedAt)
	if err != nil {
		return planner.Snapshot{}, fmt.Errorf("read frozen plan: %w", err)
	}
	if err := json.Unmarshal(execution, &result.Execution); err != nil {
		return planner.Snapshot{}, fmt.Errorf("decode frozen execution: %w", err)
	}
	if result.Execution.SchemaVersion != planner.PlanSchemaVersion {
		return planner.Snapshot{}, fmt.Errorf("read frozen plan: unsupported snapshot schema %d", result.Execution.SchemaVersion)
	}
	digest, err := planner.ExecutionDigest(result.Execution)
	if err != nil {
		return planner.Snapshot{}, fmt.Errorf("check frozen execution: %w", err)
	}
	if projectID != result.Execution.ProjectID || digest != result.Digest {
		return planner.Snapshot{}, errors.New("frozen execution differs from stored project or digest")
	}
	result.CreatedAt = result.CreatedAt.UTC()
	return result, nil
}
