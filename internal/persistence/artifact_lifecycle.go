package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

var _ artifact.LifecycleIndex = ArtifactIndex{}

// FindLifecycle returns the exact indexed versions's lifecycle and body metadata.
func (s ArtifactIndex) FindLifecycle(ctx context.Context, ref contract.Ref) (artifact.LifecycleRecord, error) {
	indexed, err := s.Find(ctx, ref)
	if err != nil {
		return artifact.LifecycleRecord{}, err
	}
	return artifact.LifecycleRecord{
		Record: indexed.Record, State: artifact.Availability(indexed.Availability), Retained: indexed.Retained,
	}, nil
}

// Retain records a decision to keep a body if cleanup has not started.
func (s ArtifactIndex) Retain(ctx context.Context, ref contract.Ref) error {
	return artifactWriteResult(s.DB.ExecContext(ctx, `
		UPDATE artifacts SET retained = true
		WHERE file_id = $1 AND version = $2 AND availability = 'available'`, ref.ID, ref.Version))
}

// Before a producer Run is terminal its output may be the only durable copy.
// Enforce this in the same write as consumer holds, even across restart.
const activeArtifactSQL = `(EXISTS (
 SELECT 1 FROM artifact_uses u WHERE u.artifact_id=a.artifact_id AND u.released_at IS NULL
) OR EXISTS (
 SELECT 1 FROM runs r WHERE r.run_id=a.producer_run AND r.finished_at IS NULL
))`

// HasUnreleasedUses includes unresolved producers as well as durable consumers.
func (s ArtifactIndex) HasUnreleasedUses(ctx context.Context, ref contract.Ref) (bool, error) {
	var active bool
	err := s.DB.QueryRowContext(ctx, `
		SELECT `+activeArtifactSQL+` FROM artifacts a WHERE a.file_id = $1 AND a.version = $2`, ref.ID, ref.Version).Scan(&active)
	if err != nil {
		return false, fmt.Errorf("check active artifact uses: %w", err)
	}
	return active, nil
}

// BeginCleanup records a cleanup intent, protecting an active durable use even
// if it was registered after an earlier read by the caller.
func (s ArtifactIndex) BeginCleanup(ctx context.Context, ref contract.Ref) error {
	result, err := s.DB.ExecContext(ctx, `
		UPDATE artifacts a SET availability = 'cleanup_pending'
		WHERE a.file_id = $1 AND a.version = $2 AND a.availability = 'available' AND NOT a.retained
		AND NOT `+activeArtifactSQL, ref.ID, ref.Version)
	if err := artifactWriteResult(result, err); err != artifact.ErrLifecycleChanged {
		return err
	}
	active, err := s.HasUnreleasedUses(ctx, ref)
	if err != nil {
		return err
	}
	if active {
		return artifact.ErrArtifactInUse
	}
	return artifact.ErrLifecycleChanged
}

// ChangeAvailability records a verified result while preserving version identity.
func (s ArtifactIndex) ChangeAvailability(ctx context.Context, ref contract.Ref, from, to artifact.Availability) error {
	if (from == artifact.Missing || from == artifact.Corrupt) &&
		(to == artifact.Available || to == artifact.Missing || to == artifact.Corrupt) && from != to {
		return artifactWriteResult(s.DB.ExecContext(ctx, `
			UPDATE artifacts SET availability = $4
			WHERE file_id = $1 AND version = $2 AND availability = $3
			AND producer_attempt IS NOT NULL AND producer_output IS NOT NULL
			AND (retained OR expires_at IS NULL OR expires_at > statement_timestamp())`, ref.ID, ref.Version, from, to))
	}
	if !(from == artifact.Available && (to == artifact.Missing || to == artifact.Corrupt) ||
		from == artifact.CleanupPending && to == artifact.Expired) {
		return artifact.ErrLifecycleChanged
	}
	return artifactWriteResult(s.DB.ExecContext(ctx, `
		UPDATE artifacts SET availability = $4
		WHERE file_id = $1 AND version = $2 AND availability = $3`, ref.ID, ref.Version, from, to))
}

func artifactWriteResult(result sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("write artifact lifecycle state: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("confirm artifact lifecycle state: %w", err)
	}
	if count != 1 {
		return artifact.ErrLifecycleChanged
	}
	return nil
}

// IndexedBodyKeys lists indexed ownership, including unavailable versions.
func (s ArtifactIndex) IndexedBodyKeys(ctx context.Context) (map[string]artifact.BodyExpectation, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT body_key, file_id, version::text, availability, size_bytes FROM artifacts")
	if err != nil {
		return nil, fmt.Errorf("query artifact body keys: %w", err)
	}
	defer rows.Close()
	keys := make(map[string]artifact.BodyExpectation)
	for rows.Next() {
		var key string
		var expected artifact.BodyExpectation
		if err := rows.Scan(&key, &expected.Ref.ID, &expected.Ref.Version, &expected.State, &expected.SizeBytes); err != nil {
			return nil, fmt.Errorf("decode indexed body key: %w", err)
		}
		keys[key] = expected
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read indexed body keys: %w", err)
	}
	return keys, nil
}

// FindBoundUse requires the same Run, Attempt, operation, slot and immutable
// artifact version, and a persisted use that has not been released.
func (s ArtifactIndex) FindBoundUse(ctx context.Context, use artifact.BoundUse) (artifact.LifecycleRecord, error) {
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return artifact.LifecycleRecord{}, fmt.Errorf("begin bound artifact lookup: %w", err)
	}
	defer tx.Rollback()
	var found bool
	err = tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM artifact_uses u JOIN attempts t
				ON t.run_id=u.run_id AND t.step_key=u.step_key AND t.attempt_id=u.attempt_id
			JOIN artifacts f ON f.artifact_id=u.artifact_id
			WHERE u.run_id=$1 AND u.step_key=$2 AND u.attempt_id=$3 AND t.operation_id=$4
				AND u.input_slot=$5 AND f.file_id=$6 AND f.version=$7 AND u.released_at IS NULL
				AND `+inputProjectSQL+`
		)`, use.RunID, use.StepKey, use.AttemptID, use.OperationID, use.Slot, use.Ref.ID, use.Ref.Version).Scan(&found)
	if err != nil {
		return artifact.LifecycleRecord{}, fmt.Errorf("read active artifact use: %w", err)
	}
	if !found {
		return artifact.LifecycleRecord{}, artifact.ErrUnavailable
	}
	indexed, err := s.find(ctx, tx, use.Ref)
	if err != nil {
		return artifact.LifecycleRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return artifact.LifecycleRecord{}, fmt.Errorf("confirm active artifact use: %w", err)
	}
	return artifact.LifecycleRecord{Record: indexed.Record, State: artifact.Availability(indexed.Availability), Retained: indexed.Retained}, nil
}

// HasReplaySample checks an immutable, project-owned capture for a new plan.
func (s ArtifactIndex) HasReplaySample(ctx context.Context, ref contract.Ref, projectID string, maxBytes int64) (bool, error) {
	return s.hasProjectSample(ctx, ref, projectID, maxBytes, contract.Ref{ID: "http-capture", Version: "v1"}, "capture")
}

// HasComparisonSample checks the registered JSONL version before freezing it.
func (s ArtifactIndex) HasComparisonSample(ctx context.Context, ref contract.Ref, projectID string) (bool, error) {
	return s.hasProjectSample(ctx, ref, projectID, capability.ComparisonInputMaxBytes, capability.ComparisonInputRef, "")
}

func (s ArtifactIndex) hasProjectSample(ctx context.Context, ref contract.Ref, projectID string, maxBytes int64, kind contract.Ref, output string) (bool, error) {
	indexed, err := s.Find(ctx, ref)
	if errors.Is(err, artifact.ErrNotIndexed) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if indexed.Kind != kind ||
		indexed.Availability != string(artifact.Available) || indexed.ExpiredForNewUse ||
		indexed.Body.SizeBytes <= 0 || indexed.Body.SizeBytes > maxBytes {
		return false, nil
	}
	if indexed.Identity.UploadKey != "" {
		return projectID != "" && indexed.ProjectID == projectID, nil
	}
	var owned bool
	err = s.DB.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM artifacts a JOIN runs r ON r.run_id=a.producer_run
			JOIN plans p ON p.plan_id=r.plan_id
			WHERE a.file_id=$1 AND a.version::text=$2 AND ($4='' OR a.producer_output=$4) AND p.project_id=$3)`,
		ref.ID, ref.Version, projectID, output).Scan(&owned)
	if err != nil {
		return false, fmt.Errorf("verify sample project: %w", err)
	}
	return owned, nil
}
