package persistence

import (
	"context"
	"fmt"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// CleanupCandidates returns an owned page of due or interrupted versions.
// The cursor advances over scanned rows, including versions still within Run
// retention. Only Lifecycle.Cleanup can admit deletion, after a fresh check.
func (s ArtifactIndex) CleanupCandidates(ctx context.Context, after contract.Ref) ([]contract.Ref, contract.Ref, error) {
	if after.Version == "" {
		after.Version = "0"
	}
	now := s.now()
	rows, err := s.DB.QueryContext(ctx, artifactSelect+`
 WHERE (a.file_id,a.version)>($1,$2) AND NOT a.retained
 AND (a.availability='cleanup_pending' OR
 (a.availability='available' AND (a.expires_at <= $3 OR r.finished_at IS NOT NULL)))
 ORDER BY a.file_id,a.version LIMIT 128`, after.ID, after.Version, now)
	if err != nil {
		return nil, contract.Ref{}, fmt.Errorf("read cleanup candidates: %w", err)
	}
	defer rows.Close()
	var cursor contract.Ref
	var refs []contract.Ref
	for rows.Next() {
		row, err := scanArtifact(rows, now)
		if err != nil {
			return nil, contract.Ref{}, err
		}
		cursor = row.Ref
		if row.Availability == string(artifact.CleanupPending) || row.ExpiredForNewUse {
			refs = append(refs, row.Ref)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, contract.Ref{}, err
	}
	return refs, cursor, nil
}
