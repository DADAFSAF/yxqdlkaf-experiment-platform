package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// RunEvidenceReader reads only committed Run evidence associations.
type RunEvidenceReader struct{ Artifacts ArtifactIndex }

// RunEvidence combines the original Run association with the indexed artifact.
// Transport projects the public fields and keeps the physical key private.
type RunEvidence struct {
	ID         string
	RunID      string
	StepKey    string
	AttemptID  string
	ObservedAt time.Time
	GapReason  string
	Artifact   *IndexedArtifact
}

// ListEvidence returns a stable page of original evidence IDs in one Run.
func (e RunEvidenceReader) ListEvidence(ctx context.Context, runID, after string, limit int) ([]string, error) {
	tx, err := e.Artifacts.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, fmt.Errorf("begin evidence list: %w", err)
	}
	defer tx.Rollback()
	var original string
	if err := tx.QueryRowContext(ctx, "SELECT run_id FROM runs WHERE run_id=$1", runID).Scan(&original); err != nil {
		return nil, fmt.Errorf("resolve evidence run: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT evidence_id FROM evidence WHERE run_id=$1 AND evidence_id COLLATE "C">$2
		ORDER BY evidence_id COLLATE "C" LIMIT $3`, runID, after, limit)
	if err != nil {
		return nil, fmt.Errorf("query evidence page: %w", err)
	}
	defer rows.Close()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("decode evidence ID: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read evidence page: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("confirm evidence list: %w", err)
	}
	return ids, nil
}

// Runtime outputs must come from the exact producing step and attempt.
const producedEvidenceSQL = `a.producer_run=v.run_id AND a.producer_step=v.step_key
    AND a.producer_attempt=v.attempt_id AND v.source_ref->'output'=to_jsonb(a.producer_output)`

// A shared upload must have been used by this Run. Released uses are
// historical evidence too. A file ID or an evidence row alone is insufficient.
const boundEvidenceSQL = `((` + producedEvidenceSQL + `) OR (
    a.upload_key IS NOT NULL AND v.attempt_id IS NULL AND v.step_key IS NULL AND v.operation_id IS NULL
    AND EXISTS (SELECT 1 FROM artifact_uses u JOIN runs owner ON owner.run_id=u.run_id
        JOIN plans p ON p.plan_id=owner.plan_id
        WHERE u.run_id=v.run_id AND u.artifact_id=a.artifact_id AND p.project_id=a.upload_project_id)
))`

// A report fixes one file version per evidence ID. A later index repair
// cannot redirect a historical download or a new evaluation to another file.
const reportFileSQL = `(
 SELECT count(*)=1 AND bool_and(
   COALESCE(item->>'step_key','')=COALESCE(v.step_key,'')
   AND COALESCE(item->'binding_missing','false'::jsonb)='false'::jsonb
   AND CASE WHEN v.artifact_id IS NULL THEN COALESCE(item#>>'{file,id}','')='' AND COALESCE(item#>>'{file,version}','')=''
            ELSE item->'file'=jsonb_build_object('id',a.file_id,'version',a.version::text) END)
 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(r.body->'evidence')='array'
   THEN r.body->'evidence' ELSE '[]'::jsonb END) item
 WHERE item->>'evidence_id'=v.evidence_id
)`

// FindEvidence returns a committed evidence association. When report is present,
// it verifies the exact Run, report version and original evaluation's frozen list.
func (e RunEvidenceReader) FindEvidence(ctx context.Context, runID, id string, report *contract.Ref) (RunEvidence, error) {
	tx, err := e.Artifacts.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return RunEvidence{}, fmt.Errorf("begin evidence lookup: %w", err)
	}
	defer tx.Rollback()
	result := RunEvidence{RunID: runID}
	var fileID sql.NullString
	var fileVersion sql.NullInt64
	var reportID, reportVersion string
	if report != nil {
		reportID, reportVersion = report.ID, report.Version
	}
	err = tx.QueryRowContext(ctx, `
		SELECT v.evidence_id,COALESCE(v.step_key,''),COALESCE(v.attempt_id,''),v.observed_at,COALESCE(v.gap_reason,''),
			a.file_id,a.version
		FROM evidence v LEFT JOIN artifacts a ON a.artifact_id=v.artifact_id
		WHERE v.run_id=$1 AND v.evidence_id=$2
          AND (v.artifact_id IS NULL OR `+boundEvidenceSQL+`)
          AND ($3='' OR EXISTS (
			SELECT 1 FROM reports r JOIN evaluations e USING(run_id,evaluation_id)
			WHERE r.run_id=v.run_id AND r.report_id=$3 AND r.version=$4 AND e.evidence_refs ? v.evidence_id
              AND `+publicationSQL+` AND `+reportFileSQL+`
		))`, runID, id, reportID, reportVersion).Scan(&result.ID, &result.StepKey, &result.AttemptID, &result.ObservedAt, &result.GapReason, &fileID, &fileVersion)
	if err != nil {
		return RunEvidence{}, fmt.Errorf("read Run-scoped evidence: %w", err)
	}
	if fileID.Valid != fileVersion.Valid {
		return RunEvidence{}, errors.New("inconsistent evidence artifact reference")
	}
	if fileID.Valid {
		indexed, err := e.Artifacts.find(ctx, tx, contract.Ref{ID: fileID.String, Version: strconv.FormatInt(fileVersion.Int64, 10)})
		if err != nil {
			return RunEvidence{}, err
		}
		result.Artifact = &indexed
	}
	result.ObservedAt = result.ObservedAt.UTC()
	if err := tx.Commit(); err != nil {
		return RunEvidence{}, fmt.Errorf("confirm evidence snapshot: %w", err)
	}
	return result, nil
}
