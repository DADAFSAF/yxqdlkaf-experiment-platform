package persistence

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
)

type RunSummary struct {
	ID       string    `json:"run_id"`
	Project  string    `json:"project_id"`
	Name     string    `json:"name"`
	Status   string    `json:"status"`
	Accepted time.Time `json:"accepted_at"`
}
type ReviewSummary struct {
	ID      string    `json:"retrospective_id"`
	Version string    `json:"version"`
	Title   string    `json:"title"`
	Created time.Time `json:"created_at"`
	Count   int       `json:"report_count"`
}
type ConsoleHistory struct{ DB *sql.DB }

func (s ConsoleHistory) Runs(ctx context.Context, q string, offset int) ([]RunSummary, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT r.run_id,p.project_id,v.definition->>'name',r.status,r.accepted_at
 FROM runs r JOIN plans p ON p.plan_id=r.plan_id JOIN scenario_versions v ON v.scenario_id=p.scenario_id AND v.version=p.scenario_version
 WHERE strpos(lower(concat_ws(' ',r.run_id,p.project_id,v.definition->>'name',r.status)),lower($1))>0
 ORDER BY r.accepted_at DESC,r.run_id DESC LIMIT 21 OFFSET $2`, q, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []RunSummary{}
	for rows.Next() {
		var item RunSummary
		if err := rows.Scan(&item.ID, &item.Project, &item.Name, &item.Status, &item.Accepted); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s ConsoleHistory) Reviews(ctx context.Context, q, run string, offset int) ([]ReviewSummary, error) {
	rows, err := s.DB.QueryContext(ctx, `WITH heads AS (
 SELECT DISTINCT ON (retrospective_id) retrospective_id,version,body->>'title' AS title,created_at
 FROM retrospectives WHERE NOT (source_ref ? 'deleted_at')
 ORDER BY retrospective_id,substring(version from 2)::bigint DESC)
 SELECT h.retrospective_id,h.version,h.title,h.created_at,count(*)
 FROM heads h JOIN retrospective_reports x ON x.retrospective_id=h.retrospective_id AND x.retrospective_version=h.version
 JOIN reports r ON r.report_id=x.report_id AND r.version=x.report_version
 GROUP BY h.retrospective_id,h.version,h.title,h.created_at
 HAVING bool_or(strpos(lower(concat_ws(' ',h.title,h.retrospective_id,r.run_id,r.report_id)),lower($1))>0)
 AND ($2='' OR bool_or(r.run_id=$2))
 ORDER BY h.created_at DESC,h.retrospective_id DESC LIMIT 21 OFFSET $3`, q, run, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ReviewSummary{}
	for rows.Next() {
		var item ReviewSummary
		if err := rows.Scan(&item.ID, &item.Version, &item.Title, &item.Created, &item.Count); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// Serialize edits and deletion on the same immutable first revision.
func lockReview(ctx context.Context, tx *sql.Tx, id string) error {
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT NOT (source_ref ? 'deleted_at') FROM retrospectives WHERE retrospective_id=$1 AND version='v1' FOR UPDATE`, id).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !active {
		return retrospective.ErrConflict
	}
	return err
}

func (s ConsoleHistory) DeleteReview(ctx context.Context, id, version string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockReview(ctx, tx, id); err != nil {
		return err
	}
	if err = checkReviewBase(ctx, tx, id, version); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE retrospectives SET source_ref=source_ref || jsonb_build_object('deleted_at', statement_timestamp()) WHERE retrospective_id=$1`, id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Call after lockReview so concurrent writers cannot advance the head.
func checkReviewBase(ctx context.Context, tx *sql.Tx, id, version string) error {
	var head string
	err := tx.QueryRowContext(ctx, `SELECT version FROM retrospectives WHERE retrospective_id=$1 ORDER BY substring(version from 2)::bigint DESC LIMIT 1`, id).Scan(&head)
	if err != nil {
		return err
	}
	if head != version {
		return &retrospective.VersionConflict{Current: head}
	}
	return nil
}
