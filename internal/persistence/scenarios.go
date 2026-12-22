package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

var _ scenario.Store = Scenarios{}

// Scenarios stores append-only scenario versions. Initialize DB with an open PostgreSQL pool.
type Scenarios struct {
	DB *sql.DB
	// RestoreTest permits only copies and revisions and marks each inserted row.
	RestoreTest bool
}

// Append creates a root, a copy, or a revision from the exact baseVersion. A
// successful append never changes the definition of an existing version.
func (s Scenarios) Append(ctx context.Context, definition scenario.Definition, baseVersion, createdBy string) (scenario.Version, error) {
	if s.RestoreTest {
		if baseVersion == "" && definition.From == nil {
			return scenario.Version{}, &scenario.FieldError{Field: "from", Detail: "restore verification requires a saved source version"}
		}
		createdBy = restoreTestAuthor
	}
	if !definition.Ref.Valid() || createdBy == "" {
		return scenario.Version{}, errors.New("append scenario: version and creation source are required")
	}
	if err := definition.ValidateProject(); err != nil {
		return scenario.Version{}, fmt.Errorf("append scenario: %w", err)
	}
	var fromID, fromVersion any
	if definition.From != nil {
		if !definition.From.Valid() || definition.From.ID == definition.Ref.ID {
			return scenario.Version{}, errors.New("append scenario: copy lineage requires an exact version of a different scenario")
		}
		fromID, fromVersion = definition.From.ID, definition.From.Version
	}
	body, err := json.Marshal(definition)
	if err != nil {
		return scenario.Version{}, fmt.Errorf("encode scenario version: %w", err)
	}
	version := scenario.Version{Definition: definition, BaseVersion: baseVersion}
	err = s.DB.QueryRowContext(ctx, `
		WITH candidate AS (SELECT $4::jsonb AS definition)
		INSERT INTO scenario_versions (
			scenario_id, version, project_id, definition, digest, created_by, created_at,
			base_version, copied_from_scenario_id, copied_from_version
		)
		SELECT $1, $2, $3, definition, encode(sha256(convert_to(definition::text, 'UTF8')), 'hex'),
			$5, CURRENT_TIMESTAMP, NULLIF($6, ''), $7, $8
		FROM candidate
		ON CONFLICT DO NOTHING
		RETURNING digest, created_at`, definition.Ref.ID, definition.Ref.Version, definition.ProjectID,
		string(body), createdBy, baseVersion, fromID, fromVersion).Scan(&version.Digest, &version.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return scenario.Version{}, scenario.ErrRevisionConflict
	}
	if err != nil {
		return scenario.Version{}, fmt.Errorf("append scenario version: %w", err)
	}
	version.CreatedAt = version.CreatedAt.UTC()
	return version, nil
}

// Find reads exactly one saved definition, including its original copy source.
func (s Scenarios) Find(ctx context.Context, ref scenario.Ref) (scenario.Definition, error) {
	version, err := s.FindVersion(ctx, ref)
	return version.Definition, err
}

// FindVersion reads a saved definition and checks it against the stored digest.
func (s Scenarios) FindVersion(ctx context.Context, ref scenario.Ref) (scenario.Version, error) {
	var version scenario.Version
	var body []byte
	var projectID string
	var intact, sourceMatches bool
	err := s.DB.QueryRowContext(ctx, `
		SELECT project_id, definition, digest, COALESCE(base_version,''), created_at,
			digest = encode(sha256(convert_to(definition::text, 'UTF8')), 'hex'),
			(definition->'from') IS NOT DISTINCT FROM
				CASE WHEN copied_from_scenario_id IS NOT NULL THEN
					jsonb_build_object('id',copied_from_scenario_id,'version',copied_from_version)
				END
		FROM scenario_versions WHERE scenario_id = $1 AND version = $2`,
		ref.ID, ref.Version).Scan(&projectID, &body, &version.Digest, &version.BaseVersion, &version.CreatedAt, &intact, &sourceMatches)
	if err != nil {
		return scenario.Version{}, fmt.Errorf("read scenario version: %w", err)
	}
	if !intact {
		return scenario.Version{}, errors.New("stored scenario definition differs from its digest")
	}
	if !sourceMatches {
		return scenario.Version{}, errors.New("stored scenario copy source differs from its version reference")
	}
	if err := json.Unmarshal(body, &version.Definition); err != nil {
		return scenario.Version{}, fmt.Errorf("decode scenario version: %w", err)
	}
	if version.Definition.Ref != ref || version.Definition.ProjectID != projectID {
		return scenario.Version{}, errors.New("stored scenario definition differs from its version or project")
	}
	version.CreatedAt = version.CreatedAt.UTC()
	return version, nil
}

// Head returns the sole version without a successor in the scenario's linear history.
func (s Scenarios) Head(ctx context.Context, id string) (scenario.Ref, error) {
	var version string
	err := s.DB.QueryRowContext(ctx, `
		SELECT current.version FROM scenario_versions current
		WHERE current.scenario_id=$1 AND NOT EXISTS (
			SELECT 1 FROM scenario_versions successor
			WHERE successor.scenario_id=current.scenario_id AND successor.base_version=current.version
		)`, id).Scan(&version)
	if err != nil {
		return scenario.Ref{}, fmt.Errorf("read latest scenario version: %w", err)
	}
	return scenario.Ref{ID: id, Version: version}, nil
}

// RunMatchesScenario checks the saved plan lineage for a source Run.
func (s Scenarios) RunMatchesScenario(ctx context.Context, runID string, ref scenario.Ref) (bool, error) {
	var matches bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (
   SELECT 1 FROM runs r JOIN plans p ON p.plan_id = r.plan_id
   WHERE r.run_id = $1 AND p.scenario_id = $2 AND p.scenario_version = $3
 )`, runID, ref.ID, ref.Version).Scan(&matches)
	return matches, err
}
